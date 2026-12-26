package agent_run

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestRunStreamWaitDoesNotPollOrConsume(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store, err := NewRedisStore(client)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	id := Snapshot{TenantUUID: uuid.NewString(), Env: "dev", RunID: uuid.NewString(), SessionID: uuid.NewString(),
		MessageID: uuid.NewString(), TraceID: uuid.NewString(), Status: "accepted", DeadlineAt: time.Now().Add(time.Minute)}
	created, err := store.Create(ctx, id)
	require.NoError(t, err)
	before := server.CommandCount()
	ready, err := store.WaitForEvents(ctx, id, created.EventSeq)
	require.NoError(t, err)
	require.False(t, ready)
	require.Equal(t, before+1, server.CommandCount(), "quiet subscriptions should issue a single blocking read")
	done := make(chan error, 1)
	go func() {
		changed, err := store.WaitForEvents(ctx, id, created.EventSeq)
		if err == nil && !changed {
			err = ErrConflict
		}
		done <- err
	}()
	_, err = store.Transition(ctx, id, created.Version, "planning", "agent_run.plan_created")
	require.NoError(t, err)
	require.NoError(t, <-done)
	ready, err = store.WaitForEvents(ctx, id, created.EventSeq)
	require.NoError(t, err)
	require.True(t, ready)
	events, err := store.Events(ctx, id.TenantUUID, id.Env, id.RunID, created.EventSeq, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	cancel()
	_, err = store.WaitForEvents(ctx, id, events[0].Seq)
	require.ErrorIs(t, err, context.Canceled)
}

func TestPublicTasksKeepBusinessOutcomeAndHideExecutionState(t *testing.T) {
	tasks := []TaskSnapshot{{TaskID: "goal_01", Status: "completed", ReasonCode: "routing.goal.awaiting_approval",
		LeaseOwner: "private-worker", ExecutionToken: "private-token", ResultRef: "private-result", EvidenceRef: "private-evidence",
		ExecutionResultRef: "private-object", ExecutionEvidenceRef: "private-path", DependsOn: []string{"source"}}}
	public := PublicTasks(tasks)
	require.Equal(t, "awaiting_approval", public[0].RoutingStatus())
	raw, err := json.Marshal(public)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private")
	public[0].DependsOn[0] = "changed"
	require.Equal(t, "source", tasks[0].DependsOn[0])
	require.Equal(t, "private-token", tasks[0].ExecutionToken)
}
