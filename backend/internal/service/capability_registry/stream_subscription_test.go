package capability_registry

import (
	"context"
	"io"
	"testing"

	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/capability_registry"
	"github.com/stretchr/testify/require"
)

type subscriptionReader struct {
	outcome string
	err     error
}

func (r subscriptionReader) RealtimeAuditOutcome() string { return r.outcome }
func (r subscriptionReader) Read([]byte) (int, error)     { return 0, r.err }
func (r subscriptionReader) Close() error                 { return nil }

func TestSubscriptionAuditDisposition(t *testing.T) {
	for _, tc := range []struct {
		outcome string
		err     error
		cancel  bool
		end     subscriptionEnd
	}{
		{"reconnect", io.EOF, false, "reconnect"},
		{"reconnect", io.ErrUnexpectedEOF, false, ""},
		{"ready", io.EOF, false, ""},
		{"ready", io.EOF, true, "caller_canceled"},
		{"ready", context.Canceled, true, "caller_canceled"},
		{"ready", context.Canceled, false, ""},
		{"ready", context.DeadlineExceeded, false, ""},
		{"ready", io.ErrUnexpectedEOF, true, ""},
		{"", context.Canceled, true, ""},
		{"REALTIME_UNAVAILABLE", io.EOF, false, ""},
		{"REALTIME_GRANT_REQUIRED", io.EOF, true, ""},
		{"REALTIME_CURSOR_EXPIRED", io.EOF, false, ""},
		{"REALTIME_ENTRY_INVALID", io.EOF, false, ""},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		if tc.cancel {
			cancel()
		}
		in := idleInvocationForAudit()
		in.CapabilityID = realtimeStreamID
		in.ResponsePayload = map[string]any{"stream": true}
		reader := subscriptionReader{tc.outcome, tc.err}
		calls := 0
		body := auditedStreamBody{ReadCloser: reader, finish: realtimeFinish(ctx, reader, in.ResponsePayload, func(status, reason string) {
			calls++
			in.Status, in.ErrorSummary = status, reason
		})}
		_, err := body.Read(make([]byte, 1))
		require.ErrorIs(t, err, tc.err)
		require.NoError(t, body.Close())
		cancel()
		require.Equal(t, 1, calls)
		require.Equal(t, tc.end != "", optionalInvocation(in), tc)
		if tc.end != "" {
			require.Equal(t, tc.end, in.ResponsePayload["stream_end"])
		} else {
			require.Equal(t, "failed", in.Status)
			require.NotEmpty(t, in.ErrorSummary)
		}
	}
}

func TestSubscriptionAuditRequiresVerifiedEndAndNoSubscribers(t *testing.T) {
	db := newAuditMemoryDB(t)
	bus := &tierBus{status: "unrouted"}
	a := NewAuditService(AuditServiceOptions{Tiered: true, EventBus: bus, TraceRepo: repo.NewInvocationTraceRepository(db), EventRepo: repo.NewCapabilityEventPublicationRepository(db)})
	in := idleInvocationForAudit()
	in.CapabilityID = realtimeStreamID
	in.ResponsePayload = map[string]any{"stream": true, "stream_end": "reconnect"}
	require.False(t, optionalInvocation(in))
	in.ResponsePayload["stream_end"] = subscriptionEnd("reconnect")
	a.RecordInvocation(context.Background(), in)
	for _, model := range []any{&models.InvocationTrace{}, &models.CapabilityEventPublication{}} {
		var n int64
		require.NoError(t, db.Model(model).Count(&n).Error)
		require.Zero(t, n)
	}
	bus.status = "published"
	in.TraceID = "subscribed"
	a.RecordInvocation(context.Background(), in)
	require.Equal(t, 2, bus.calls)
	for _, model := range []any{&models.InvocationTrace{}, &models.CapabilityEventPublication{}} {
		var n int64
		require.NoError(t, db.Model(model).Count(&n).Error)
		require.EqualValues(t, 1, n)
	}
}
