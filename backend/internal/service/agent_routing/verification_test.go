package agent_routing

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT010PrivateUsageAndReplay(t *testing.T) {
	for _, mode := range []string{"checked", "missing", "provider_error", "foreign", "wrong_version", "duplicate", "expired", "mismatched_value"} {
		t.Run(mode, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			o.options.Coverage = func(_ context.Context, r Run, in q.Intake, text string, targets []CoverageTarget) (q.BindingPlan, error) {
				id := in.Active[0].ID
				target := targets[0]
				val := h.sample.String()
				if mode == "mismatched_value" {
					val = uuid.NewString()
				}
				b := &q.Consumer{Kind: "capability", Ref: target.Target, Version: target.Version, Input: "/sample", Unit: "enum", Values: []string{val}}
				return q.BindingPlan{Snapshot: r.Snapshot, Terms: []q.Term{{Term: "sample", Binding: b}},
					Facts: []q.Fact{{Item: id, Term: "sample", Unit: "enum", Value: val}},
					Steps: []q.StepBinding{{Node: target.Goal, Uses: []q.Use{{Item: id, Kind: b.Kind, Ref: b.Ref, Version: b.Version, Input: b.Input, Output: "/value"}}}}}, nil
			}
			plan, _, err := o.PlanSession(ctx, run, Request{Text: "预览样品"}, h.selectText(h.pick(src.Namespace+".query")))
			require.NoError(t, err)
			_, goals, err := o.read(ctx, run, plan.ID)
			require.NoError(t, err)
			g := goals[0]
			require.Equal(t, "selected", g.Decision.Outcome)
			before, err := o.Verification(ctx, run, plan.ID)
			require.NoError(t, err)
			require.Equal(t, "unverified", before.Items[0].Usage)
			id := uuid.New()
			looked := 0
			if mode != "missing" {
				o.options.Usage = func(ctx context.Context, s Scope, op, receipt uuid.UUID) (*q.Proof, error) {
					looked++
					require.Equal(t, run.Scope, s)
					if mode == "provider_error" {
						return nil, ErrDenied
					}
					task, err := findTask(o.registry.db, run, plan.ID, g, false)
					require.NoError(t, err)
					require.Equal(t, *task.Operation, op)
					ready := true
					a, _ := attemptFor(g.Intake, task, run, g, Receipt{Operation: op, Ref: receipt, Condition: &ready, Value: "ready"})
					field := q.FieldProof{Reader: g.Intake.Coverage.Steps[0].Uses[0], Usage: "applied", Outcome: "satisfied"}
					p := &q.Proof{ID: id, Attempt: a, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute), Fields: []q.FieldProof{field}}
					switch mode {
					case "foreign":
						p.Tenant = uuid.New()
					case "wrong_version":
						p.Fields[0].Reader.Version = "v999"
					case "duplicate":
						p.Fields = append(p.Fields, field)
					case "expired":
						p.ExpiresAt = time.Now()
					}
					return p, nil
				}
			}
			p, err := o.Execute(ctx, run, plan.ID, g.ID)
			require.NoError(t, err)
			require.Equal(t, "completed", p.Status)
			again, err := o.Execute(ctx, run, plan.ID, g.ID)
			require.NoError(t, err)
			require.Equal(t, p, again)
			replay, err := o.Reconcile(ctx, run, plan.ID, g.ID)
			require.NoError(t, err)
			require.Equal(t, p, replay)
			raw, _ := json.Marshal(p)
			require.NotContains(t, string(raw), id.String())
			require.NotContains(t, string(raw), "Checked")
			report, err := o.Verification(ctx, run, plan.ID)
			require.NoError(t, err)
			require.Equal(t, mode == "checked", report.RequiredSatisfied)
			view := o.ReplyCoverage(ctx, run, plan.ID)
			require.Len(t, view, 1)
			if mode == "checked" {
				require.Equal(t, "met", view[0].Result)
			} else {
				require.Equal(t, "unknown", view[0].Result)
			}
			if mode == "checked" {
				require.Equal(t, "applied", report.Items[0].Usage)
				require.Equal(t, []uuid.UUID{id}, report.Items[0].Evidence)
			} else {
				require.Equal(t, "unverified", report.Items[0].Usage)
				require.Empty(t, report.Items[0].Evidence)
			}
			if mode == "missing" {
				require.Zero(t, looked)
			} else {
				require.Equal(t, 1, looked)
			}
			require.EqualValues(t, 1, h.reads.Load())
			require.Zero(t, h.writes.Load()+h.checks.Load())
			d.denied = true
			require.Nil(t, o.ReplyCoverage(ctx, run, plan.ID))
			_, err = o.Verification(ctx, run, plan.ID)
			require.ErrorIs(t, err, ErrDenied)
		})
	}
}
