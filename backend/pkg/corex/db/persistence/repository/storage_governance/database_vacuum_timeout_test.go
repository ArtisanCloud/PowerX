package storagegovrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/testutil/storagepg"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Drive the actual database/sql and pgx clients against an in-memory protocol
// peer. Neither the normal connection nor CancelRequest opens a network port.
func pinnedMaintenanceClient(t *testing.T, run func(context.Context, *sql.DB, *sql.Conn) error) (*pgproto3.Backend, net.Conn, <-chan error) {
	t.Helper()
	client, server := net.Pipe()
	cancelClient, cancelServer := net.Pipe()
	cfg, err := pgx.ParseConfig("host=127.0.0.1 user=fixture database=fixture sslmode=disable")
	require.NoError(t, err)
	cfg.DialFunc = func(_ context.Context, network, _ string) (net.Conn, error) {
		if network == "pipe" {
			return cancelClient, nil
		}
		return client, nil
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(func() {
		cancel()
		server.Close()
		client.Close()
		cancelServer.Close()
		cancelClient.Close()
		db.Close()
	})
	result := make(chan error, 1)
	go func() {
		c, err := db.Conn(ctx)
		if err != nil {
			result <- err
			return
		}
		defer c.Close()
		result <- run(ctx, db, c)
	}()
	pg := pgproto3.NewBackend(server, server)
	_, err = pg.ReceiveStartupMessage()
	require.NoError(t, err)
	pg.Send(&pgproto3.AuthenticationOk{})
	pg.Send(&pgproto3.BackendKeyData{ProcessID: 412, SecretKey: 38})
	pg.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	require.NoError(t, pg.Flush())
	return pg, cancelServer, result
}

func TestMaintenanceRootPGXTimeoutIsNotADenial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active bool
		pg, _, result := pinnedMaintenanceClient(t, func(ctx context.Context, _ *sql.DB, c *sql.Conn) error {
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: c}), &gorm.Config{DisableAutomaticPing: true})
			if err != nil {
				return err
			}
			r := &DatabaseMaintenanceRepository{db: db, schema: "fixture"}
			check, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			active, err = r.RootActive(check, 7)
			return err
		})
		message, err := pg.Receive()
		require.NoError(t, err)
		require.IsType(t, &pgproto3.Parse{}, message)
		query := message.(*pgproto3.Parse).Query
		require.Contains(t, query, `FROM "fixture"."iam_user" AS u`)
		require.Contains(t, query, "u.id = $1 AND u.is_root = $2 AND u.status = $3 AND u.deleted_at IS NULL")
		// Withhold the server's reply until the read deadline expires.
		require.ErrorIs(t, <-result, context.DeadlineExceeded)
		require.False(t, active)
	})
}

func TestIncrementalVacuumPoolTimeoutCancelsOnlyPinnedPGXSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var poolWaits int64
		pg, cancelServer, result := pinnedMaintenanceClient(t, func(ctx context.Context, db *sql.DB, c *sql.Conn) error {
			_, err := runGuardedIncrementalVacuum(ctx, func(check context.Context) (bool, error) {
				// The pinned command occupies the only connection in the pool.
				_, err := incrementalWALFiles(check, db)
				return false, err
			}, func(work context.Context) error {
				_, err := c.ExecContext(work, "VACUUM fixture")
				return err
			})
			poolWaits = db.Stats().WaitCount
			return err
		})
		query, err := pg.Receive()
		require.NoError(t, err)
		require.Equal(t, &pgproto3.Query{String: "VACUUM fixture"}, query)
		// The caller returns before the server even reads the cancel message.
		require.ErrorIs(t, <-result, ErrIncrementalWALProbeTimeout)
		require.EqualValues(t, 1, poolWaits)
		packet, err := pgproto3.NewBackend(cancelServer, cancelServer).ReceiveStartupMessage()
		require.NoError(t, err)
		require.Equal(t, &pgproto3.CancelRequest{ProcessID: 412, SecretKey: 38}, packet)
		require.NoError(t, cancelServer.Close())
	})
}

func TestIncrementalNativePostgresVacuumProbeTimeoutAndReconnect(t *testing.T) {
	pool := storagepg.Open(t)
	pool.SetMaxOpenConns(2)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var data string
	require.NoError(t, pool.QueryRowContext(ctx, "SHOW data_directory").Scan(&data))
	r := NewDatabaseMaintenanceRepository(db, data, data)
	name := pgx.Identifier{"public", "probe_" + uuid.NewString()}.Sanitize()
	_, err = pool.ExecContext(ctx, "CREATE TABLE "+name+" AS SELECT 7 AS id")
	require.NoError(t, err)
	defer func() {
		clean, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_, err := pool.ExecContext(clean, "DROP TABLE "+name)
		require.NoError(t, err)
	}()

	// Both connections are occupied. VACUUM blocks on the fixture table,
	// while its read-only WAL guard times out obtaining a third connection.
	holder, err := pool.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer holder.Rollback()
	_, err = holder.ExecContext(ctx, "LOCK TABLE "+name+" IN SHARE UPDATE EXCLUSIVE MODE")
	require.NoError(t, err)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	var old MaintenanceSession
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT pid,backend_start,set_config('application_name',$1,false)
FROM pg_stat_activity WHERE pid=pg_backend_pid()`, "px.dbmaint."+uuid.NewString()).Scan(&old.PID, &old.StartedAt, &old.Application))
	err = r.vacuumIncrementalTail(ctx, conn, name, 1<<30, old.PID, &MaintenanceIncrementalBatch{})
	require.ErrorIs(t, err, ErrIncrementalWALProbeTimeout)
	require.Positive(t, pool.Stats().WaitCount)
	_ = conn.Close()
	require.Eventually(t, func() bool {
		active, err := r.SessionActive(ctx, old, false)
		return err == nil && !active
	}, 3*time.Second, 50*time.Millisecond)
	// The original lock must still be ours to release.
	require.NoError(t, holder.Rollback())
	next, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer next.Close()
	var pid, id int
	require.NoError(t, next.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid))
	require.NotEqual(t, old.PID, pid)
	require.NoError(t, r.vacuumIncrementalTail(ctx, next, name, 1<<30, pid, &MaintenanceIncrementalBatch{}))
	require.NoError(t, next.QueryRowContext(ctx, "SELECT id FROM "+name).Scan(&id))
	require.Equal(t, 7, id)
}

func TestIncrementalPersistentTableLockReturnsToWorkerAfterOneRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		checks := 0
		pg, _, result := pinnedMaintenanceClient(t, func(ctx context.Context, _ *sql.DB, c *sql.Conn) error {
			return prepareIncrementalTail(ctx, c, "fixture", MaintenanceTable{}, 1, 2,
				func() error { checks++; return nil }, func() error { return nil }, 1<<30)
		})
		exchange := func(statement string, response pgproto3.BackendMessage, state byte) {
			t.Helper()
			query, err := pg.Receive()
			require.NoError(t, err)
			require.Equal(t, &pgproto3.Query{String: statement}, query)
			pg.Send(response)
			pg.Send(&pgproto3.ReadyForQuery{TxStatus: state})
			require.NoError(t, pg.Flush())
		}
		for range 2 {
			exchange("begin", &pgproto3.CommandComplete{CommandTag: []byte("BEGIN")}, 'T')
			exchange("LOCK TABLE ONLY fixture IN SHARE UPDATE EXCLUSIVE MODE NOWAIT",
				&pgproto3.ErrorResponse{Severity: "ERROR", Code: "55P03", Message: "lock not available"}, 'E')
			exchange("rollback", &pgproto3.CommandComplete{CommandTag: []byte("ROLLBACK")}, 'I')
		}
		require.ErrorIs(t, <-result, ErrIncrementalTableLock)
		require.Equal(t, 2, checks)
		require.Equal(t, incrementalTableLockRetry, time.Since(start))
	})
}

func TestIncrementalVacuumProbeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		waited, err := runGuardedIncrementalVacuum(t.Context(), func(ctx context.Context) (bool, error) {
			calls++
			if calls == 1 {
				return true, nil
			}
			<-ctx.Done()
			return false, fmt.Errorf("read WAL: %w", ctx.Err())
		}, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		require.ErrorIs(t, err, ErrIncrementalWALProbeTimeout)
		require.True(t, waited)
		require.Equal(t, 2, calls)
		require.Equal(t, 2*time.Second, time.Since(start))
	})
}

func TestIncrementalVacuumOnlyRetriesOwnProbeTimeout(t *testing.T) {
	userCancel := &pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"}
	lost := errors.New("connection lost")
	wal := &IncrementalWALStop{Phase: "vacuum", Metric: "wal_file_bytes", LimitBytes: 10, ObservedBytes: 20}
	for _, tc := range []struct {
		name       string
		probeErr   error
		commandErr error
		want       error
	}{
		{"unrelated_deadline", context.DeadlineExceeded, context.Canceled, context.DeadlineExceeded},
		{"disk", ErrMaintenanceDisk, context.Canceled, ErrMaintenanceDisk},
		{"wal", wal, context.Canceled, wal},
		{"query_cancelled", userCancel, context.Canceled, userCancel},
		{"concurrent_cancel", nil, userCancel, userCancel},
		{"concurrent_disconnect", nil, lost, lost},
		{"concurrent_success", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				_, err := runGuardedIncrementalVacuum(t.Context(), func(ctx context.Context) (bool, error) {
					if tc.probeErr != nil {
						return false, tc.probeErr
					}
					<-ctx.Done()
					return false, ctx.Err()
				}, func(ctx context.Context) error {
					<-ctx.Done()
					return tc.commandErr
				})
				require.ErrorIs(t, err, tc.want)
				require.NotErrorIs(t, err, ErrIncrementalWALProbeTimeout)
			})
		})
	}
}

func TestIncrementalVacuumPreservesResultDuringRootCheckCancellation(t *testing.T) {
	unavailable := errors.New("Root lookup timed out")
	for _, result := range []error{nil, &pgconn.PgError{Code: "57014"}, errors.New("connection lost"), context.Canceled} {
		parent, cancel := context.WithCancelCause(t.Context())
		_, err := runGuardedIncrementalVacuum(parent, func(context.Context) (bool, error) {
			return false, nil
		}, func(context.Context) error {
			cancel(unavailable)
			return result
		})
		if result == context.Canceled {
			require.ErrorIs(t, err, unavailable)
		} else {
			require.ErrorIs(t, err, result)
		}
	}
}

func TestIncrementalVacuumParentStopsPendingProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
		defer cancel()
		var exited bool
		_, err := runGuardedIncrementalVacuum(parent, func(ctx context.Context) (bool, error) {
			<-ctx.Done()
			exited = true
			return false, ctx.Err()
		}, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		require.True(t, exited)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotErrorIs(t, err, ErrIncrementalWALProbeTimeout)
	})
}
