package runtime

import (
	"context"
	"testing"

	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSPUStatusReplyAsksForCode(t *testing.T) {
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New()}, ID: uuid.New(), Revision: uuid.New()}
	states := []routing.Projection{{Goal: "goal_01", Status: "clarify", Reason: "routing.spu_code_required"}}
	_, err := businessReply(context.Background(), run, states)
	require.Error(t, err)
	ctx := evidence.WithLedger(context.Background())
	result, err := businessReply(ctx, run, states)
	require.NoError(t, err)
	require.Contains(t, result.Data["content"], "请提供完整的 SPU 编码")
	require.Equal(t, "needs_input", result.Metadata["outcome"])
	require.Equal(t, true, result.Metadata["durable_response_verified"])
	require.NoError(t, evidence.Verify(ctx, result.Data["response_envelope"]))
	for _, value := range []string{"草稿", "已发布", "审核中"} {
		ctx := evidence.WithLedger(context.Background())
		result, err := businessReply(ctx, run, []routing.Projection{{Goal: "goal_01", Status: "completed", Reason: "routing.receipt_verified", Value: value}})
		require.NoError(t, err)
		require.Contains(t, result.Data["content"], value)
		require.Equal(t, "completed", result.Metadata["outcome"])
		require.NoError(t, evidence.Verify(ctx, result.Data["response_envelope"]))
	}
}
