package agent_routing

import (
	"context"
	"testing"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT011RecheckCannotResumeOrWrite(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	change := h.pick(src.Namespace + ".change")
	prior, _, err := o.PlanSession(ctx, run, Request{Text: "提交甲的申请"}, h.selectText(change))
	require.NoError(t, err)
	state, err := o.Execute(ctx, run, prior.ID, prior.Goals[0].ID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_confirmation", state.Status)
	before := h.judgments.Load()
	next := run
	next.ID, next.Revision, next.Message = uuid.New(), uuid.New(), uuid.New()
	plan, _, err := o.PlanSession(ctx, next, Request{Text: "再核对丙是否需要提醒"}, func(ctx context.Context, text string, options []Candidate) ([]byte, error) {
		for _, opt := range options {
			require.Equal(t, src.Namespace+".query", opt.ID)
		}
		return h.selectText(change)(ctx, text, options)
	})
	require.NoError(t, err)
	require.Equal(t, "blocked", plan.Goals[0].Outcome)
	info, err := o.Requirements(ctx, next, plan.ID)
	require.NoError(t, err)
	require.Equal(t, "recheck", info.Kind)
	require.Nil(t, info.Previous)
	states, err := o.Current(ctx, run, prior.ID)
	require.NoError(t, err)
	require.Equal(t, state, states[0])
	require.Equal(t, before, h.judgments.Load())
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestT011OnlyExplainAffectedBranch(t *testing.T) {
	left, right, rule := uuid.New(), uuid.New(), uuid.NewString()
	c := q.BoundCoverage{
		Items: []q.Decision{{ID: left.String(), Status: "blocked", Reason: "dependency", BlockedBy: []string{rule}},
			{ID: right.String(), Status: "blocked", Reason: "unavailable"}, {ID: rule, Status: "blocked", Reason: "conflict"}},
		Steps: []q.BoundStep{{Uses: []q.Use{{Item: left}}}, {Uses: []q.Use{{Item: right}}}},
	}
	require.Equal(t, "data_conflict", coverageReason(&c, 0))
	require.Equal(t, "unavailable", coverageReason(&c, 1))
	c.Items[2].Reason = "denied"
	require.Equal(t, "revoked", coverageReason(&c, 0))
}
