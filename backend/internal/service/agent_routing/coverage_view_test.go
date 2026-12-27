package agent_routing

import (
	"encoding/json"
	"testing"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT012CoverageAudience(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	p, _, err := o.PlanSession(ctx, run, Request{Text: "PRIVATE-123，按销量排序"}, h.selectText())
	require.NoError(t, err)
	member := reqctx.WithIsRoot(ctx, false)
	items := o.ReplyCoverage(member, run, p.ID)
	require.Len(t, items, 2)
	require.Equal(t, "blocked", items[0].Stage)
	require.Equal(t, "unused", items[0].Result)
	require.Empty(t, TraceGaps(member, h.db, run))
	root := reqctx.WithIsRoot(ctx, true)
	gaps := TraceGaps(root, h.db, run)
	require.Len(t, gaps, 2)
	require.Equal(t, "unavailable", gaps[0].Category)
	for _, value := range []any{items, gaps} {
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		for _, private := range []string{"PRIVATE", run.Message.String(), run.Snapshot.String(), p.ID.String(), src.Namespace, run.Subject, "销量"} {
			require.NotContains(t, string(raw), private)
		}
	}
	for _, other := range []struct {
		field string
		id    uuid.UUID
	}{{"tenant", uuid.New()}, {"session", uuid.New()}, {"message", uuid.New()}, {"snapshot", uuid.New()}} {
		wrong := run
		switch other.field {
		case "tenant":
			wrong.Tenant = other.id
		case "session":
			wrong.Session = other.id
		case "message":
			wrong.Message = other.id
		case "snapshot":
			wrong.Snapshot = other.id
		}
		require.Empty(t, TraceGaps(root, h.db, wrong))
		require.Empty(t, o.ReplyCoverage(root, wrong, p.ID))
	}
	require.Empty(t, TraceGaps(reqctx.WithUserUUID(root, uuid.NewString()), h.db, run))
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestT012GapImpact(t *testing.T) {
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	in := q.Intake{Active: []q.Fragment{{ID: a}, {ID: b}, {ID: c}, {ID: d}}}
	plan := &q.BoundCoverage{Items: []q.Decision{
		{ID: a.String(), Status: "needs_extension", Reason: "missing_consumer", Level: "L5"},
		{ID: b.String(), Status: "blocked", Reason: "dependency"},
		{ID: c.String(), Status: "blocked", Reason: "denied"},
		{ID: d.String(), Status: "blocked", Reason: "dependency"},
	}, Dependencies: map[uuid.UUID][]uuid.UUID{b: {a}, c: {a}, d: {b, c}}}
	gaps := q.RedactedGaps(in, plan)
	require.Len(t, gaps, 4)
	require.Equal(t, "capability", gaps[0].Category)
	require.Equal(t, 3, gaps[0].Affected)
	require.Equal(t, "access", gaps[2].Category)
	require.Equal(t, []int{2, 3}, gaps[3].Requires)
	plan.Items[0].ID = "foreign"
	require.Nil(t, q.RedactedGaps(in, plan))
}
