package agent_routing

import (
	"testing"
	"time"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func nextReadTurn(run Run) Run {
	run.ID, run.Message, run.Revision, run.Snapshot = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	return run
}

func TestBusinessReadClarification(t *testing.T) {
	for _, scenario := range []string{"continue", "session", "user", "expired", "other_message", "denied", "resolver", "two_goals", "same_message", "action", "changed_revision", "tampered", "not_answer"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			req := Request{Text: "查询进度"}
			route := src.Namespace + ".query"
			if scenario == "resolver" {
				route = src.Namespace + ".change"
			}
			prompt := proposal{Routes: []string{route}, Inputs: map[string]any{}}
			choose := h.selectText(prompt)
			if scenario == "two_goals" {
				choose = h.selectText(prompt, prompt)
			}
			if scenario == "action" {
				req = Request{Action: &Action{ID: src.Namespace + ".check", Inputs: map[string]any{}}}
			}
			first, _, err := o.Plan(ctx, run, req, choose)
			require.NoError(t, err)
			require.Equal(t, "clarify", first.Goals[0].Outcome)
			next := nextReadTurn(run)
			answer := Request{Text: h.sample.String()}
			switch scenario {
			case "session":
				next.Session = uuid.New()
			case "user":
				next.Subject = uuid.NewString()
				ctx = reqctx.WithUserUUID(ctx, next.Subject)
			case "expired":
				require.NoError(t, h.db.Model(&m.RoutingTask{}).Where("plan_uuid = ?", first.ID).
					Update("expires_at", run.Deadline.Add(-2*time.Minute)).Error)
			case "other_message":
				_, _, err = o.Plan(ctx, nextReadTurn(run), Request{Text: "换个话题"}, h.selectText([]proposal{}...))
				require.NoError(t, err)
			case "denied":
				d.denied = true
			case "same_message":
				next.Message = run.Message
			case "changed_revision":
				_, err := o.registry.Publish(ctx, run.Scope, src, 1, document(src.Namespace, 2))
				require.NoError(t, err)
			case "tampered":
				require.NoError(t, h.db.Model(&m.RoutingTask{}).Where("plan_uuid = ?", first.ID).Update("digest", "invalid").Error)
			case "not_answer":
				answer.Text = "确认"
			}
			selection := h.selectText([]proposal{}...)
			second, handled, err := o.Plan(ctx, next, answer, selection)
			require.NoError(t, err)
			require.True(t, handled)
			if scenario == "continue" {
				require.Equal(t, "selected", second.Goals[0].Outcome)
				for i := 0; i < 2; i++ {
					result, err := o.Execute(ctx, next, second.ID, second.Goals[0].ID)
					require.NoError(t, err)
					require.Equal(t, "样品已完成", result.Value)
				}
				require.EqualValues(t, 1, h.reads.Load())
				third, _, err := o.Plan(ctx, nextReadTurn(next), answer, selection)
				require.NoError(t, err)
				require.Equal(t, "no_match", third.Goals[0].Outcome)
			} else {
				require.Contains(t, []string{"no_match", "blocked"}, second.Goals[0].Outcome)
				require.Zero(t, h.reads.Load())
			}
			require.Zero(t, h.writes.Load())
			require.Zero(t, h.judgments.Load())
		})
	}
}

func TestBusinessLiteralOnly(t *testing.T) {
	for _, code := range []string{"PX-001", "WO123", "42", "PX-BAG-NAVY", "SPU_LINEN", "spu_code=ABC"} {
		_, ok := clarificationValue(code, "spu_code", Field{Type: "string"}, true)
		require.True(t, ok, code)
	}
	for _, other := range []string{"确认", "yes", "true", "YES", "CONFIRM", "cancel-order", "PX--BAG", "PX-BAG-", "PX-BAG NAVY",
		"退货 PX-001", "PX-01 PX-02", "PX-01\nPX-02", "code=PX-01"} {
		_, ok := clarificationValue(other, "spu_code", Field{Type: "string"}, true)
		require.False(t, ok, other)
	}
	_, generic := clarificationValue("PX-BAG-NAVY", "description", Field{Type: "string"}, false)
	require.False(t, generic)
	number, ok := clarificationValue("42", "price", Field{Type: "number"}, false)
	require.True(t, ok)
	require.Equal(t, 42.0, number)
	_, ok = clarificationValue("true", "active", Field{Type: "boolean"}, false)
	require.False(t, ok)
}

func TestBusinessEmptyRequiresRegisteredReadReceipt(t *testing.T) {
	for _, scenario := range []string{"empty", "undeclared", "denied", "write"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			if scenario == "write" {
				d.resources[h.write].PublicValues[EmptyResult] = "无匹配记录"
				_, err := o.registry.Publish(ctx, run.Scope, src, 0, samplePackage(src.Namespace))
				require.ErrorIs(t, err, ErrDependency)
				return
			}
			if scenario != "undeclared" {
				resource := d.resources[h.query]
				resource.PublicValues = map[string]string{EmptyResult: "无匹配记录"}
				d.resources[h.query] = resource
			}
			h.register(t, ctx, o, src, run.Scope)
			require.NoError(t, h.db.Exec("UPDATE samples SET status = ?", EmptyResult).Error)
			p := h.pick(src.Namespace + ".query")
			if scenario == "denied" {
				p.Inputs["sample"] = uuid.NewString()
			}
			dependent := h.pick(src.Namespace + ".query")
			dependent.DependsOn, dependent.When = []int{0}, "if_false"
			plan, _, err := o.Plan(ctx, run, Request{Text: "查询进度"}, h.selectText(p, dependent))
			require.NoError(t, err)
			if scenario != "denied" {
				_, err = o.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
				require.NoError(t, err)
			}
			want := map[string]string{"empty": "routing.empty_result", "undeclared": "routing.reconciliation_required", "denied": "routing.object_denied"}
			states, err := o.Current(ctx, run, plan.ID)
			require.NoError(t, err)
			require.Equal(t, want[scenario], states[0].Reason)
			events, err := o.History(ctx, run, plan.ID, 0)
			require.NoError(t, err)
			if scenario == "empty" {
				require.Equal(t, states[0], events[len(events)-1].Projection)
				child, err := o.Execute(ctx, run, plan.ID, plan.Goals[1].ID)
				require.NoError(t, err)
				require.Equal(t, "skipped", child.Status)
				require.EqualValues(t, 1, h.reads.Load())
			}
			require.Zero(t, h.writes.Load())
		})
	}
}
