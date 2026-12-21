package knowledge_space

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestHostDocumentWorkerConnectionPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		refused := fmt.Errorf("connect: %w", &pgconn.PgError{Code: "53300"})
		fatal := &pgconn.PgError{Code: "42501"}
		wake := make(chan struct{}, 1)
		wake <- struct{}{}
		var waits []time.Duration
		last := time.Now()
		err := runHostDocumentWorker(context.Background(), wake, func(context.Context) (bool, error) {
			waits = append(waits, time.Since(last))
			last = time.Now()
			switch len(waits) {
			case 8:
				return true, nil // recovery resets the next backoff
			case 9:
				return true, refused // failed finalization must not spin
			case 10:
				return false, fatal
			default:
				return false, refused
			}
		})
		require.ErrorIs(t, err, fatal)
		require.Equal(t, []time.Duration{
			0, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
			16 * time.Second, 30 * time.Second, 30 * time.Second, 0, time.Second,
		}, waits)
		require.Len(t, wake, 1, "a pending wake cannot bypass connection backoff")
	})
}

func TestHostDocumentWorkerCancelsConnectionWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(100*time.Millisecond, cancel)
		started := time.Now()
		err := runHostDocumentWorker(ctx, nil, func(context.Context) (bool, error) {
			return false, &pgconn.PgError{Code: "53300"}
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 100*time.Millisecond, time.Since(started))
	})
}

func TestHostDocumentWorkerDoesNotRetryErrorText(t *testing.T) {
	other := errors.New("unrelated error mentioning 53300")
	calls := 0
	err := runHostDocumentWorker(context.Background(), nil, func(context.Context) (bool, error) {
		calls++
		require.Equal(t, 1, calls)
		return false, other
	})
	require.ErrorIs(t, err, other)
}
