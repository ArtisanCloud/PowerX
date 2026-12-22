package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	trace "github.com/ArtisanCloud/PowerX/internal/service/agent_trace"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/stretchr/testify/require"
)

// Exercise the actual Admin admission, worker reload, task outbox, SQL skill
// state, final message, SSE replay and Trace report on the very same Run.
func TestBusinessRuntimeAdminSubscription(t *testing.T) {
	for _, tc := range []struct {
		name    string
		goals   []string
		outcome string
		reads   int32
	}{
		{"success", []string{queryProposal}, "completed", 1},
		{"partial", []string{queryProposal, writeProposal}, "partial", 1},
		{"denied", []string{reviewProposal}, "blocked", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, db, ctx, cfg := adminRunFixture(t)
			ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			snapshot, _ := ResourceSnapshotFromContext(ctx)
			require.NoError(t, db.Exec(`CREATE TABLE agents (id integer primary key, uuid text, env text, tenant_uuid text, status text, deleted_at datetime)`).Error)
			require.NoError(t, db.Exec(`INSERT INTO agents (id,uuid,env,tenant_uuid,status) VALUES (7,?,?,?,'active')`, snapshot.AgentUUID, "dev", snapshot.TenantUUID).Error)
			require.NoError(t, db.AutoMigrate(&dbmodel.AgentSkillBinding{}, &dbmodel.AgentSessionSkillState{}))
			require.NoError(t, db.Create(&dbmodel.AgentSkillBinding{Env: "dev", TenantUUID: &snapshot.TenantUUID, AgentID: 7, SkillID: "skill.review"}).Error)
			svc.Loader.authz = &adminTestPermissions{allowed: true}
			svc.Loader.snapshots = adminTestSnapshot{snapshot}
			svc.Loader.config = adminTestConfig{cfg}
			f, _ := routeRuntime(t, tc.goals...)
			f.run, _ = businessRun(ctx)
			f.snapshot, f.grantAgent, f.objectTenant = snapshot, f.run.Agent, f.run.Tenant
			_, err := f.router.Registry().Publish(reqctx.WithIsRoot(ctx, true), f.run.Scope, f.source, 0, []byte(routeFixturePackage))
			require.NoError(t, err)
			id, err := svc.Admit(ctx, "review", cfg, "", "business-session")
			require.NoError(t, err)
			require.Equal(t, f.run.ID.String(), id.RunID)
			disconnected := errors.New("close stream")
			var cursor uint64
			err = svc.Subscribe(ctx, id.RunID, 0, func(n uint64, event string, payload any) error {
				if n > 0 {
					cursor = n
					return disconnected
				}
				return nil
			})
			require.ErrorIs(t, err, disconnected)
			require.Positive(t, cursor)
			queue := svc.Queue.(*event_bus.RedisStreamTaskDriver)
			builder := &ServiceSessionPlanBuilder{Loader: svc.Loader, Engine: f.engine, Objects: svc.Objects,
				Budget: &agent_run.PlanBudget{MaxSteps: 8, MaxCapabilityCalls: 4},
				Pool:   func(flowschema.PlanTask) (string, error) { return "agent-task-workers", nil }}
			executor := &ServiceSessionTaskExecutor{Runs: svc.Store, Objects: svc.Objects, Invoker: &ManagerTaskInvoker{Manager: f.engine.mgr}, Loader: svc.Loader}
			current := id
			for i := 0; i < 6 && !adminTerminal(current.Status); i++ {
				items, err := queue.Dequeue(ctx, id.TenantUUID+":"+id.Env, agent_run.AgentTaskSubscriber, "workers", "worker", 10, 10*time.Millisecond)
				require.NoError(t, err)
				require.NotEmpty(t, items)
				for _, item := range items {
					if item.Message.ID == id.RunID+":0:plan:1" {
						require.NoError(t, svc.Store.ProcessPlanningDelivery(ctx, queue, item, builder))
					} else {
						require.NoError(t, svc.Store.ProcessDelivery(ctx, queue, item, executor))
					}
				}
				current, err = svc.Store.Get(ctx, id.TenantUUID, id.Env, id.RunID)
				require.NoError(t, err)
			}
			require.Equal(t, "completed", current.Status)
			var reply, content any
			for _, start := range []uint64{cursor, current.EventSeq} {
				last, finals := start, 0
				require.NoError(t, svc.Subscribe(ctx, id.RunID, start, func(n uint64, event string, payload any) error {
					if n > 0 {
						require.Equal(t, last+1, n)
						last = n
					}
					if event == dto.EventFinal {
						finals++
						out := payload.(map[string]any)
						require.Equal(t, tc.outcome == "completed", out["success"])
						data := out["data"].(map[string]any)
						view := data["business_reply"].(map[string]any)
						require.Equal(t, tc.outcome, view["outcome"])
						require.Equal(t, data["response_envelope"].(map[string]any)["source_digest"], view["source_digest"])
						require.Len(t, view["items"], len(tc.goals))
						require.NotEmpty(t, data["content"])
						require.NotContains(t, data["content"], "已核验完成")
						if reply != nil {
							require.Equal(t, reply, view)
							require.Equal(t, content, data["content"])
						}
						reply, content = view, data["content"]
						raw, err := json.Marshal(payload)
						require.NoError(t, err)
						require.Contains(t, string(raw), `"outcome":"`+tc.outcome+`"`)
						require.NotContains(t, string(raw), "PRIVATE-123")
						require.NotContains(t, string(raw), "agent-runs/")
					}
					return nil
				}))
				require.Equal(t, current.EventSeq, last)
				require.Equal(t, 1, finals)
			}
			var messages []dbmodel.AgentChatMessage
			require.NoError(t, db.Where("role = ?", "assistant").Find(&messages).Error)
			require.Len(t, messages, 1)
			require.Equal(t, tc.outcome, messages[0].Meta["outcome"])
			require.Equal(t, reply, messages[0].Meta["business_reply"])
			require.Equal(t, content, messages[0].Content)
			var states []dbmodel.AgentSessionSkillState
			require.NoError(t, db.Where("skill_id = ?", routeGoalRef).Find(&states).Error)
			require.Len(t, states, len(tc.goals))
			report, err := svc.BuildReport(ctx, trace.AgentReportQuery{TenantUUID: id.TenantUUID, SessionID: id.SessionID, MessageID: id.MessageID, RunID: id.RunID})
			require.NoError(t, err)
			require.Empty(t, report.ArtifactRefs)
			seen := 0
			for _, node := range report.Nodes {
				require.NotContains(t, node.Attributes, "fence")
				if node.NodeID == routeReplyID {
					seen++
					require.Equal(t, tc.outcome, node.Attributes["outcome"])
				}
			}
			require.Equal(t, 1, seen)
			seen = 0
			for _, entry := range report.Timeline {
				if entry.NodeID == routeReplyID && entry.Attributes["outcome"] != nil {
					seen++
					require.Equal(t, tc.outcome, entry.Attributes["outcome"])
					if tc.outcome != "blocked" {
						require.Empty(t, entry.ErrorCode)
					}
				}
			}
			require.Equal(t, 1, seen)
			require.EqualValues(t, 1, f.selections.Load())
			require.Equal(t, tc.reads, f.reads.Load())
			require.Zero(t, f.writes.Load())
		})
	}
}
