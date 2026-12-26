package agent_routing

import (
	"context"
	"encoding/json"
	"testing"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT008UnmatchedItemsStayPrivate(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	p, _, err := o.PlanSession(ctx, run, Request{Text: "未知统计，按销量排序"}, h.selectText([]proposal{}...))
	require.NoError(t, err)
	_, gs, err := o.read(ctx, run, p.ID)
	require.NoError(t, err)
	c := gs[0].Intake.Coverage
	require.NotNil(t, c)
	require.Equal(t, map[string]int{"blocked": 2}, c.Counts)
	for _, d := range c.Items {
		require.Empty(t, d.Level)
		require.Equal(t, "unavailable", d.Reason)
	}
	require.Zero(t, h.reads.Load()+h.writes.Load()+h.judgments.Load())
}

func TestT008CoverageBeforeResolverAndDispatch(t *testing.T) {
	for _, mode := range []string{"preview", "denied", "unavailable", "revoked", "wrong_version", "wrong_snapshot", "not_independent", "unreviewed"} {
		t.Run(mode, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			read, change := h.pick(src.Namespace+".query"), h.pick(src.Namespace+".change")
			req := Request{Text: "预览样品，计算损失后提交"}
			calls := 0
			o.options.Coverage = func(_ context.Context, r Run, in q.Intake, text string, targets []CoverageTarget) (q.BindingPlan, error) {
				calls++
				require.Equal(t, req.Text, text)
				require.Len(t, in.Active, 2)
				require.Len(t, targets, 2)
				target := targets[0]
				require.Equal(t, h.query.ID, target.Target)
				b := &q.Consumer{Kind: "capability", Ref: target.Target, Version: target.Version, Input: "/sample", Unit: "enum", Values: []string{"visible"}}
				preview := in.Active[0].ID
				plan := q.BindingPlan{Snapshot: r.Snapshot,
					Terms: []q.Term{{Term: "sample", Binding: b}, {Term: "loss", Extension: "L5"}},
					Facts: []q.Fact{{Item: preview, Term: "sample", Unit: "enum", Value: "visible"}, {Item: in.Active[1].ID, Term: "loss", Unit: "enum", Value: "rank"}},
					Steps: []q.StepBinding{
						{Node: target.Goal, IndependentPreview: true, Uses: []q.Use{{Item: preview, Kind: b.Kind, Ref: b.Ref, Version: b.Version, Input: b.Input}}},
						{Node: targets[1].Goal, IndependentPreview: true},
					},
				}
				switch mode {
				case "wrong_version":
					b.Version = "99"
					plan.Steps[0].Uses[0].Version = "99"
				case "wrong_snapshot":
					plan.Snapshot = uuid.New()
				case "denied":
					plan.Terms[1] = q.Term{Term: "loss", Blocker: "denied"}
				case "unavailable":
					plan.Terms = plan.Terms[:1]
				case "unreviewed":
					plan.Facts = plan.Facts[:1]
				case "not_independent":
					plan.Steps[0].IndependentPreview = false
				}
				return plan, nil
			}
			plan, _, err := o.PlanSession(ctx, run, req, h.selectText(read, change))
			require.NoError(t, err)
			replay, _, err := o.PlanSession(ctx, run, req, nil)
			require.NoError(t, err)
			require.Equal(t, plan, replay)
			require.Equal(t, 1, calls)
			require.Zero(t, h.judgments.Load())
			if mode == "revoked" {
				d.denied = true
			}
			if mode == "preview" || mode == "revoked" {
				require.Len(t, plan.Goals, 2)
				require.Equal(t, "selected", plan.Goals[0].Outcome)
				require.Equal(t, "blocked", plan.Goals[1].Outcome)
				_, gs, err := o.read(ctx, run, plan.ID)
				require.NoError(t, err)
				require.True(t, gs[0].Intake.Coverage.Steps[0].Preview)
				require.Equal(t, "L5", gs[0].Intake.Coverage.Items[1].Level)
			} else {
				require.Equal(t, "blocked", plan.Goals[0].Outcome)
			}
			for _, g := range plan.Goals {
				result, err := o.Execute(ctx, run, plan.ID, g.ID)
				if mode != "revoked" {
					require.NoError(t, err)
				}
				public, _ := json.Marshal([]any{plan, result})
				for _, secret := range []string{"L5", "loss", h.query.ID, "/sample", "Coverage", "missing_consumer"} {
					require.NotContains(t, string(public), secret)
				}
			}
			if mode == "preview" {
				require.EqualValues(t, 1, h.reads.Load())
			} else {
				require.Zero(t, h.reads.Load())
			}
			require.Zero(t, h.writes.Load()+h.judgments.Load())
		})
	}
}
