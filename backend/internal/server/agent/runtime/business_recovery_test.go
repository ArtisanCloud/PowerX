package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// 模拟已送达但响应丢失的接收器。回执查询只接受原操作号。
type noticeReceiver struct {
	*routingFixture
	mode      string
	receipt   routing.Receipt
	lookups   int
	recipient uuid.UUID
	body      string
}

func (n *noticeReceiver) Invoke(ctx context.Context, c routing.Call) (routing.Receipt, error) {
	if n.mode == "read_timeout" {
		n.reads.Add(1)
		return routing.Receipt{}, context.DeadlineExceeded
	}
	receipt, err := n.routingFixture.Invoke(ctx, c)
	if err != nil {
		return routing.Receipt{}, err
	}
	n.receipt = receipt
	n.recipient = c.Object.ID
	n.body, _ = c.Inputs["code"].(string)
	return routing.Receipt{}, context.DeadlineExceeded
}

func (n *noticeReceiver) Reconcile(_ context.Context, c routing.Call) (routing.Receipt, error) {
	n.lookups++
	if c.Operation != n.receipt.Operation || c.Inputs != nil || c.Object.ID != n.recipient || n.mode == "pending" {
		return routing.Receipt{}, routing.ErrDependency
	}
	result := n.receipt
	if n.mode == "foreign" {
		result.Tenant = uuid.New()
	}
	return result, nil
}

func (n *noticeReceiver) install(t *testing.T, coverage routing.CoverageProvider) {
	t.Helper()
	_, selectGoal := n.engine.mgr.BusinessRouting()
	router, err := routing.NewRouter(n.router.Registry(), n, routing.Options{MaxGoals: 8, Approvals: BusinessApprovals{}, Coverage: coverage})
	require.NoError(t, err)
	n.router = router
	n.engine.mgr.SetBusinessRouting(router, selectGoal)
}

func TestT011S2ApprovedNotification(t *testing.T) {
	for _, mode := range []string{"delivered", "pending", "foreign", "revoked", "changed", "expired"} {
		t.Run(mode, func(t *testing.T) {
			f, ctx := routeRuntime(t, writeProposal)
			receiver := &noticeReceiver{routingFixture: f, mode: mode}
			receiver.install(t, nil)
			recipient := f.obj
			result, plan, err := f.engine.RunPlanInvoke(ctx, "仅提醒甲", nil, "", &captureSink{})
			require.NoError(t, err)
			require.Equal(t, "awaiting_approval", result.Metadata["outcome"])
			require.Zero(t, f.writes.Load())
			var a dbmodel.AgentCapabilityApproval
			var task m.RoutingTask
			require.NoError(t, f.db.Take(&a).Error)
			require.NoError(t, f.db.Take(&task).Error)
			require.NotEmpty(t, a.TaskDigest)
			require.Equal(t, task.Digest, a.TaskDigest)
			service := NewCapabilityApprovalService(f.db)
			require.NoError(t, service.ApproveByTenantAdmin(ctx, f.run.Env, f.run.Tenant.String(), a.UUID, uuid.NewString()))
			resume, err := service.LoadApprovedForResume(ctx, f.run.Env, f.run.Tenant.String(), f.run.Subject, f.run.Agent, f.run.Session, a.UUID)
			require.NoError(t, err)
			ctx, err = ContextWithCapabilityApprovals(ctx, []CapabilityApproval{resume.Approval})
			require.NoError(t, err)
			ctx = context.WithValue(ctx, "runtime_approved_resume", true)
			approved, ok, err := f.engine.BusinessApprovalPlan(ctx, resume)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, *plan, approved)
			switch mode {
			case "revoked":
				f.denied.Store(true)
			case "changed":
				f.obj = uuid.New()
			case "expired":
				require.NoError(t, f.db.Model(&a).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			}
			require.NoError(t, f.engine.RunApprovedResume(ctx, approved, &captureSink{}))
			id := uuid.MustParse(strings.TrimPrefix(plan.PlanID, routePlanPrefix))
			states, err := f.router.Current(ctx, f.run, id)
			require.NoError(t, err)
			require.Len(t, states, 1)
			state := states[0]
			if reason := map[string]string{"revoked": "revoked", "expired": "approval_invalid", "changed": "object_changed"}[mode]; reason != "" {
				require.Equal(t, "routing."+reason, state.Reason)
				require.Zero(t, f.writes.Load())
				require.Zero(t, receiver.lookups)
				return
			}
			require.EqualValues(t, 1, f.writes.Load())
			require.Equal(t, 1, receiver.lookups)
			require.Equal(t, recipient, receiver.recipient)
			require.Equal(t, "PRIVATE-123", receiver.body)
			require.NotEqual(t, uuid.Nil, receiver.receipt.Operation)
			if mode == "delivered" {
				require.Equal(t, "completed", state.Status)
			} else {
				require.Equal(t, "unknown", state.Status)
				require.Contains(t, businessGuidance(state).Text, "不要重复提交")
			}
			// 恢复使用同一数据库和新路由实例，先验证归档与回读没有业务副作用。
			receiver.install(t, nil)
			for range 2 {
				replay, err := f.router.Execute(ctx, f.run, id, state.Goal)
				require.NoError(t, err)
				require.Equal(t, state, replay)
				history, err := f.router.History(ctx, f.run, id, 0)
				require.NoError(t, err)
				require.Equal(t, state, history[len(history)-1].Projection)
			}
			require.Equal(t, 1, receiver.lookups)
			require.Error(t, f.engine.RunApprovedResume(ctx, approved, &captureSink{}))
			receiver.mode = "delivered"
			recovered, err := invokeBusinessTask(ctx, f.engine.mgr, approved, f.run.ID.String(), state.Goal)
			require.NoError(t, err)
			require.Equal(t, "completed", recovered.Data["routing"].(routing.Projection).Status)
			restored, err := invokeBusinessTask(ctx, f.engine.mgr, approved, f.run.ID.String(), routeReplyID)
			require.NoError(t, err)
			require.Equal(t, "completed", restored.Metadata["outcome"])
			require.EqualValues(t, 1, f.writes.Load())
			require.EqualValues(t, 1, f.selections.Load())
			if mode == "delivered" {
				require.Equal(t, 1, receiver.lookups)
			} else {
				require.Equal(t, 2, receiver.lookups)
			}
		})
	}
}

func TestT011RuleConflictAndReadFailure(t *testing.T) {
	for _, mode := range []string{"conflict", "missing_data", "read_timeout"} {
		t.Run(mode, func(t *testing.T) {
			for _, worker := range []bool{false, true} {
				f, ctx := routeRuntime(t, queryProposal)
				host := &noticeReceiver{routingFixture: f, mode: mode}
				var coverage routing.CoverageProvider
				if mode != "read_timeout" {
					coverage = func(_ context.Context, run routing.Run, in q.Intake, _ string, targets []routing.CoverageTarget) (q.BindingPlan, error) {
						ten, fourteen := 10, 14
						rules := []q.PriorityValue[int]{{Priority: 2}}
						if mode == "conflict" {
							rules = []q.PriorityValue[int]{{Priority: 2, Value: &ten}, {Priority: 2, Value: &fourteen}}
						}
						_, blocker := q.ResolvePriority(rules)
						return q.BindingPlan{Snapshot: run.Snapshot, Terms: []q.Term{{Term: "contract.interval", Blocker: blocker}},
							Facts: []q.Fact{{Item: in.Active[0].ID, Term: "contract.interval", Value: "period", Unit: "enum"}},
							Steps: []q.StepBinding{{Node: targets[0].Goal}}}, nil
					}
				}
				host.install(t, coverage)
				status, outcome, kind := "blocked", "blocked", "dataConflict"
				if mode == "missing_data" {
					kind = "missingData"
				}
				if mode == "read_timeout" {
					status, outcome, kind = "unknown", "unknown", "readUnverified"
				}
				if worker {
					f.worker(t, nil, []string{"goal." + status}, outcome)
				} else {
					result, _, err := f.engine.RunPlanInvoke(ctx, "再核对丙是否需要提醒", nil, "", &captureSink{})
					require.NoError(t, err)
					require.Equal(t, kind, result.Data["business_reply"].(businessReplyView).Items[0].Kind)
				}
				require.Zero(t, f.writes.Load())
				require.Zero(t, host.lookups)
				if mode == "read_timeout" {
					require.EqualValues(t, 1, f.reads.Load())
				} else {
					require.Zero(t, f.reads.Load())
				}
			}
		})
	}
}

func TestT011E2AndS2Archive(t *testing.T) {
	id := uuid.New()
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New()}, ID: id, Revision: businessRevision(id)}
	scope := agent_run.Snapshot{TenantUUID: run.Tenant.String(), RunID: id.String()}
	for _, tc := range []struct {
		state               routing.Projection
		kind, outcome, part string
	}{
		{routing.Projection{Status: "completed", Reason: "routing.receipt_verified", Value: "商品列表", Products: &r.Products{Items: []r.Product{}}}, "productList", "completed", "0 件"},
		{routing.Projection{Status: "denied", Reason: "routing.revoked"}, "accessChanged", "blocked", "授权"},
		{routing.Projection{Status: "unknown", Reason: "routing.spu_list_unverified"}, "productListUnverified", "unknown", "稍后再查"},
		{routing.Projection{Status: "blocked", Reason: "routing.data_conflict"}, "dataConflict", "blocked", "冲突"},
		{routing.Projection{Status: "blocked", Reason: "routing.missing_data"}, "missingData", "blocked", "补齐"},
		{routing.Projection{Status: "unknown", Reason: "routing.read_unverified"}, "readUnverified", "unknown", "稍后再查"},
		{routing.Projection{Status: "unknown", Reason: "routing.reconciliation_required"}, "unknown", "unknown", "不要重复提交"},
	} {
		ctx := evidence.WithLedger(context.Background())
		tc.state.Goal = "goal_01"
		out, err := businessReply(ctx, run, []routing.Projection{tc.state})
		require.NoError(t, err)
		require.Equal(t, tc.outcome, out.Metadata["outcome"])
		data, err := json.Marshal(out.Data)
		require.NoError(t, err)
		out.Data = nil
		require.NoError(t, json.Unmarshal(data, &out.Data))
		for range 2 {
			raw, content, err := restoreBusinessReply(ctx, scope, out, out.Data["response_envelope"].(map[string]any))
			require.NoError(t, err)
			view, err := r.DecodeBusinessReply(raw)
			require.NoError(t, err)
			require.Equal(t, tc.kind, view.Items[0].Kind)
			require.Equal(t, out.Data["content"], content)
			require.Contains(t, content, tc.part)
			if tc.outcome != "completed" {
				require.NotContains(t, content, "0 件")
			}
		}
	}
}
