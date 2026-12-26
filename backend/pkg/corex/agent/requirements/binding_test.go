package requirements

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// The fixture plays a reviewed domain adapter. Source offsets are retained,
// while the plan contains no customer names, raw quotes or contract values.
func bindSample(t *testing.T, file string) (Intake, BindingPlan) {
	t.Helper()
	s, raw, _ := sample(t, file)
	var rev revision
	var snap snapshot
	require.NoError(t, json.Unmarshal(s.Rev, &rev))
	require.NoError(t, json.Unmarshal(raw, &snap))
	in := NewIntake(uuid.New(), uuid.New(), fingerprint(s.Text))
	plan := BindingPlan{Snapshot: uuid.New(), Terms: snap.Terms}
	ids := map[string]uuid.UUID{}
	for _, item := range rev.Items {
		start := strings.Index(s.Text, item.Quote)
		require.GreaterOrEqual(t, start, 0)
		in.add(item.ID, "required", false, start, start+len(item.Quote), item.Quote)
		id := in.Active[len(in.Active)-1].ID
		ids[item.ID] = id
		fact := Fact{Item: id, Term: item.Term, Value: item.Value, Unit: item.Unit}
		for _, d := range item.DependsOn {
			fact.DependsOn = append(fact.DependsOn, ids[d])
		}
		plan.Facts = append(plan.Facts, fact)
	}
	return *in, plan
}

func stepFor(t *testing.T, p BindingPlan, id string, indexes ...int) StepBinding {
	t.Helper()
	terms := map[string]*Consumer{}
	for _, term := range p.Terms {
		terms[term.Term] = term.Binding
	}
	step := StepBinding{Node: id}
	for _, idx := range indexes {
		f := p.Facts[idx]
		b := terms[f.Term]
		require.NotNil(t, b)
		step.Uses = append(step.Uses, Use{Item: f.Item, Kind: b.Kind, Ref: b.Ref, Version: b.Version, Input: b.Input})
	}
	return step
}

func TestT008PriorityAndIsolatedPreview(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		ordinary, short, long := 7, 10, 14
		var names []string
		var pending string
		for _, customer := range []struct {
			name      string
			idle      int
			strategic bool
			contracts []*int
		}{
			{"甲", 8, false, nil}, {"乙", 9, true, []*int{&long}}, {"丙", 12, true, nil}, {"丁", 7, false, nil},
		} {
			rules := []PriorityValue[int]{{Priority: 1, Value: &ordinary}}
			if customer.strategic {
				contracts := customer.contracts
				if len(contracts) == 0 {
					contracts = []*int{nil}
					if conflict {
						contracts = []*int{&short, &long}
					}
				}
				for _, c := range contracts {
					rules = append(rules, PriorityValue[int]{Priority: 2, Value: c})
				}
			}
			days, reason := ResolvePriority(rules)
			if reason != "" {
				require.Equal(t, "丙", customer.name)
				pending = reason
				continue
			}
			if customer.idle > days {
				names = append(names, customer.name)
			}
		}
		require.Equal(t, []string{"甲"}, names)
		if conflict {
			require.Equal(t, "conflict", pending)
		} else {
			require.Equal(t, "missing_data", pending)
		}
		in, p := bindSample(t, "s1_followup")
		p.Terms[2].Blocker = pending
		preview := stepFor(t, p, "preview", 0, 1)
		preview.IndependentPreview = true
		notify := stepFor(t, p, "notify", 4)
		notify.IndependentPreview = true // cannot turn a write into a preview
		p.Steps = []StepBinding{preview, notify}
		nodes := []Node{{ID: "preview", ReadOnly: true}, {ID: "notify", DependsOn: []int{0}}}
		out, err := Bind(in, p.Snapshot, nodes, p)
		require.NoError(t, err)
		require.Equal(t, map[string]int{"ready": 2, "blocked": 2, "needs_extension": 1}, out.Counts)
		require.Equal(t, pending, out.Items[2].Reason)
		require.Empty(t, out.Items[2].Level)
		require.Equal(t, "L5", out.Items[3].Level)
		require.Len(t, out.Items[4].BlockedBy, 2)
		require.False(t, out.RequiredCovered)
		require.True(t, out.Steps[0].Preview)
		require.False(t, out.Steps[1].Allowed)
		nodes[0].ReadOnly = false
		out, err = Bind(in, p.Snapshot, nodes, p)
		require.NoError(t, err)
		require.False(t, out.Steps[0].Allowed)
	}
}

func TestT008LevelsAndVisibility(t *testing.T) {
	in, p := bindSample(t, "e1_sales")
	nodes := []Node{{ID: "list", ReadOnly: true}}
	p.Steps = []StepBinding{stepFor(t, p, "list", 0, 2, 3)}
	for _, level := range []string{"L2", "L3", "L4", "L5"} {
		p.Terms[3].Extension = level
		result, err := Bind(in, p.Snapshot, nodes, p)
		require.NoError(t, err)
		require.Equal(t, level, result.Items[1].Level)
		require.Equal(t, "L0", result.Items[0].Level)
		require.Equal(t, "dependency", result.Items[3].Reason)
		require.False(t, result.Steps[0].Allowed)
	}
	p.Terms = p.Terms[:3]
	p.Facts[3].Value = ""
	out, err := Bind(in, p.Snapshot, nodes, p)
	require.NoError(t, err)
	require.Equal(t, "unavailable", out.Items[1].Reason)
	require.Empty(t, out.Items[1].Level)
	require.Equal(t, "L1", out.Items[3].Level)
	p.Facts[3].Unit = "day"
	p.Terms = append(p.Terms, Term{Term: "sales.window", Blocker: "denied"})
	out, err = Bind(in, p.Snapshot, nodes, p)
	require.NoError(t, err)
	require.Equal(t, "denied", out.Items[1].Reason)
	require.Empty(t, out.Items[1].Level)
	require.Equal(t, "unit_mismatch", out.Items[3].Reason)
}

func TestT008NumericAndNegative(t *testing.T) {
	in, p := bindSample(t, "e1_sales")
	p.Terms[3] = Term{Term: "sales.window", Binding: &Consumer{Kind: "rule", Ref: "window", Version: "1", Input: "/days", Unit: "day", Min: "0.5", Max: "60"}}
	p.Facts[1].Value = "1.5"
	p.Steps = []StepBinding{stepFor(t, p, "read", 0, 1, 2, 3)}
	nodes := []Node{{ID: "read", ReadOnly: true}}
	report, err := Bind(in, p.Snapshot, nodes, p)
	require.NoError(t, err)
	require.Equal(t, "ready", report.Items[1].Status)
	in.Active[0].Negative = true
	_, err = Bind(in, p.Snapshot, nodes, p)
	require.Error(t, err)
	in.Active[0].Negative = false
	p.Facts[1].Item = p.Facts[0].Item
	_, err = Bind(in, p.Snapshot, nodes, p)
	require.Error(t, err)
}

func TestT008ClosedGraph(t *testing.T) {
	in, p := bindSample(t, "e1_sales")
	p.Terms[3] = Term{Term: "sales.window", Binding: &Consumer{Kind: "rule", Ref: "window", Version: "1", Input: "/days", Unit: "day", Integer: true, Min: "1", Max: "60"}}
	p.Terms[1].Binding.Values = []string{"sales_desc"}
	p.Steps = []StepBinding{stepFor(t, p, "rank", 0, 1, 2), stepFor(t, p, "limit", 3)}
	nodes := []Node{{ID: "rank", ReadOnly: true}, {ID: "limit", ReadOnly: true, DependsOn: []int{0}}}
	out, err := Bind(in, p.Snapshot, nodes, p)
	require.NoError(t, err)
	require.True(t, out.RequiredCovered)
	require.True(t, out.Steps[1].Allowed)
	require.Equal(t, 4, out.Counts["ready"])
	_, err = Bind(in, uuid.New(), nodes, p)
	require.Error(t, err)
	nodes[1].DependsOn = nil
	_, err = Bind(in, p.Snapshot, nodes, p)
	require.Error(t, err, "an earlier unrelated goal is not an upstream dependency")
	nodes[1].DependsOn = []int{0}
	p.Steps[0].Uses[0].Version = "2"
	_, err = Bind(in, p.Snapshot, nodes, p)
	require.Error(t, err)
	p.Steps[0].Uses[0].Version = "1"
	p.Facts[0].DependsOn = []uuid.UUID{p.Facts[3].Item}
	_, err = Bind(in, p.Snapshot, nodes, p)
	require.Error(t, err)
	p.Facts[0].DependsOn = nil
	p.Steps[1].Uses = nil
	out, err = Bind(in, p.Snapshot, nodes, p)
	require.NoError(t, err)
	require.False(t, out.RequiredCovered)
	require.False(t, out.Steps[0].Allowed)
	require.False(t, out.Steps[1].Allowed)
}
