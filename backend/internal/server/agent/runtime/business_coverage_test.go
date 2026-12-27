package runtime

import (
	"encoding/json"
	trace "github.com/ArtisanCloud/PowerX/internal/service/agent_trace"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"testing"
	"time"

	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/stretchr/testify/require"
)

func TestT012ReplyAndHistory(t *testing.T) {
	f, ctx := routeRuntime(t)
	ctx = evidence.WithLedger(ctx)
	result, _, err := f.engine.RunPlanInvoke(ctx, "PRIVATE-123，按销量排序", nil, "", &captureSink{})
	require.NoError(t, err)
	v := result.Data["business_reply"].(businessReplyView)
	require.Len(t, v.Coverage, 2)
	require.Equal(t, "blocked", v.Coverage[0].Stage)
	snap := agent_run.Snapshot{TenantUUID: f.run.Tenant.String(), RunID: f.run.ID.String()}
	data, err := json.Marshal(result.Data)
	require.NoError(t, err)
	result.Data = nil
	require.NoError(t, json.Unmarshal(data, &result.Data))
	envelope := result.Data["response_envelope"].(map[string]any)
	raw, _, err := restoreBusinessReply(ctx, snap, result, envelope)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "PRIVATE")
	require.NotContains(t, string(raw), "requirement_gaps")
	items := result.Data["business_reply"].(map[string]any)["coverage"].([]any)
	items[0].(map[string]any)["role"] = "window"
	_, _, err = restoreBusinessReply(ctx, snap, result, envelope)
	require.ErrorIs(t, err, routing.ErrDependency)
	require.Zero(t, f.reads.Load()+f.writes.Load())
}

func TestT012RootTraceFromDurableRun(t *testing.T) {
	f, ctx := routeRuntime(t)
	require.NoError(t, f.db.AutoMigrate(&m.AdminRunAdmission{}, &iam.User{}, &iam.Member{}))
	actor := iam.User{Status: 1, IsRoot: true}
	actor.UUID = uuid.MustParse(f.run.Subject)
	require.NoError(t, f.db.Create(&actor).Error)
	row := m.AdminRunAdmission{TenantUUID: f.run.Tenant, Env: f.run.Env, SessionUUID: f.run.Session, AgentUUID: f.run.Agent,
		SubjectUUID: actor.UUID, MessageUUID: f.run.Message, SnapshotUUID: f.run.Snapshot, SessionID: 17, MessageID: 23, AgentID: 9,
		TraceUUID: uuid.New(), DeadlineAt: f.run.Deadline}
	row.UUID = f.run.ID
	require.NoError(t, f.db.Create(&row).Error)
	f.worker(t, nil, []string{"goal.no_match"}, "blocked", func(store *agent_run.RedisStore, reply businessReplyView) {
		require.Len(t, reply.Coverage, 1)
		service := NewAdminRunService(f.db, store, nil, nil, f.run.Env, time.Minute)
		query := trace.AgentReportQuery{TenantUUID: f.run.Tenant.String(), SessionID: "17", MessageID: "23", RunID: f.run.ID.String()}
		for _, root := range []bool{false, true} {
			report, err := service.BuildReport(reqctx.WithIsRoot(ctx, root), query)
			require.NoError(t, err)
			if root {
				require.Len(t, report.RequirementGaps, 1)
				require.Equal(t, "unavailable", report.RequirementGaps[0].Category)
			} else {
				require.Empty(t, report.RequirementGaps)
			}
			require.NotContains(t, report.RunState.Summary, "requirement_gaps")
		}
	})
}
