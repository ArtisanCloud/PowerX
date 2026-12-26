package runtime_host

import (
	"bufio"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	cache "github.com/ArtisanCloud/PowerX/internal/infra/cache/runtime_host"
	"github.com/stretchr/testify/require"
)

func TestRealtimeSubscriptionRenewal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		cursor := "123-4"
		r := openRealtimeSubscription(t.Context(), RealtimeOperation{Cursor: &cursor, TenantKey: "tenant"},
			func(context.Context) error { return nil },
			func(_ context.Context, from string) ([]cache.RealtimeEntry, error) {
				time.Sleep(time.Second)
				if from == cursor {
					return []cache.RealtimeEntry{{Cursor: "124-0", Value: []byte(`{"tenant_uuid":"tenant"}`)}}, nil
				}
				return nil, nil
			})
		defer r.Close()
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.Contains(t, string(data), "event: ready")
		require.Contains(t, string(data), "event: heartbeat")
		require.Contains(t, string(data), "event: event")
		require.Contains(t, string(data), "event: reconnect\ndata: {\"cursor\":\"124-0\"}")
		require.Equal(t, "reconnect", r.RealtimeAuditOutcome())
		require.GreaterOrEqual(t, time.Since(start), 27*time.Second)
		require.Less(t, time.Since(start), 29*time.Second)
	})
}

func TestRealtimeSubscriptionErrorFrame(t *testing.T) {
	cursor := "0-0"
	for _, code := range []string{"REALTIME_GRANT_REQUIRED", "REALTIME_CURSOR_EXPIRED", "REALTIME_UNAVAILABLE"} {
		r := openRealtimeSubscription(t.Context(), RealtimeOperation{Cursor: &cursor},
			func(context.Context) error {
				if code == "REALTIME_GRANT_REQUIRED" {
					return errors.New("revoked")
				}
				return nil
			}, func(context.Context, string) ([]cache.RealtimeEntry, error) {
				if code == "REALTIME_CURSOR_EXPIRED" {
					return nil, cache.ErrRealtimeCursorExpired
				}
				return nil, errors.New("unavailable")
			})
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.Contains(t, string(data), "event: error")
		require.Equal(t, code, r.RealtimeAuditOutcome())
		require.NoError(t, r.Close())
	}
}

func TestRealtimeSubscriptionCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cursor := "0-0"
	started := make(chan struct{})
	r := openRealtimeSubscription(ctx, RealtimeOperation{Cursor: &cursor},
		func(context.Context) error { return nil },
		func(ctx context.Context, _ string) ([]cache.RealtimeEntry, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
	defer r.Close()
	scanner := bufio.NewScanner(r)
	require.True(t, scanner.Scan())
	require.Equal(t, "event: ready", scanner.Text())
	<-started
	cancel()
	for scanner.Scan() {
		require.NotContains(t, scanner.Text(), "event: error")
	}
	require.Equal(t, "ready", r.RealtimeAuditOutcome())
}
