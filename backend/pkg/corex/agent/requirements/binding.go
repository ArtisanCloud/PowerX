package requirements

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
)

// Numeric consumers must explicitly encode integer=false as well. Enum
// consumers must omit the flag under the frozen snapshot schema.
func (b binding) MarshalJSON() ([]byte, error) {
	type wire binding
	if b.Unit == "enum" {
		return json.Marshal(wire(b))
	}
	return json.Marshal(struct {
		wire
		Integer bool `json:"integer"`
	}{wire(b), b.Integer})
}

// These are internal inputs from the scoped, trusted adapter. Never decode
// them from a selector response. The consumer contract is shared with Preflight.
type Consumer = binding
type Term = term

type Fact struct {
	Item              uuid.UUID
	Term, Unit, Value string
	Negative          bool
	DependsOn         []uuid.UUID
}

type Node struct {
	ID        string
	ReadOnly  bool
	DependsOn []int // earlier goal indexes, as in the authenticated planner
}

type Use struct {
	Item                      uuid.UUID
	Kind, Ref, Version, Input string
	// Opt-in reviewed output path. Bind derives the expected normalized input
	// from the fact. Old plans omit both and remain readable without proof.
	Output    string `json:",omitempty"`
	ValueHash string `json:",omitempty"`
}

type BindingPlan struct {
	Snapshot uuid.UUID
	Terms    []Term
	Facts    []Fact
	Steps    []StepBinding
}

type StepBinding struct {
	Node               string
	IndependentPreview bool
	Uses               []Use
}

// BoundCoverage stays in the private plan. Links describe intended use, not
// evidence that a particular value was applied or a goal succeeded.
type BoundCoverage struct {
	Snapshot        uuid.UUID
	Digest          string
	Items           []Decision
	Counts          map[string]int
	RequiredCovered bool
	Steps           []BoundStep
	Dependencies    map[uuid.UUID][]uuid.UUID `json:",omitempty"`
}

type BoundStep struct {
	Node             string
	Allowed, Preview bool
	Uses             []Use
}

var ErrBinding = errors.New("requirements.invalid_binding")

// Bind joins each active source fragment exactly once, including items missing
// from the adapter. The adapter is allowed to describe gaps only in its visible
// snapshot. Absence from that snapshot never implies a development request.
func Bind(in Intake, snapshotID uuid.UUID, nodes []Node, plan BindingPlan) (*BoundCoverage, error) {
	if in.Schema != IntakeSchema || in.Plan == uuid.Nil || in.Task == uuid.Nil || in.Revision < 1 ||
		snapshotID == uuid.Nil || plan.Snapshot != snapshotID || len(in.Active) == 0 || len(in.Active) > 64 ||
		len(plan.Facts) > len(in.Active) || len(nodes) == 0 || len(nodes) > 32 || len(plan.Steps) != len(nodes) || len(plan.Terms) > 256 {
		return nil, ErrBinding
	}
	raw, err := json.Marshal(snapshot{Schema: "powerx.consumers/v1", Snapshot: snapshotID.String(), Terms: plan.Terms})
	var snap snapshot
	if err != nil || len(raw) > 1<<20 || decode("snapshot", raw, &snap) != nil {
		return nil, ErrBinding
	}
	terms, err := indexTerms(snap)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	out := &BoundCoverage{Snapshot: snapshotID, Digest: hex.EncodeToString(hash[:]), Counts: map[string]int{}, Items: make([]Decision, len(in.Active))}
	positions := map[string]int{}
	items := make([]requirement, len(in.Active))
	for i, f := range in.Active {
		id := f.ID.String()
		if _, ok := positions[id]; ok || f.ID == uuid.Nil {
			return nil, ErrBinding
		}
		positions[id] = i
		items[i] = requirement{ID: id, Required: f.Necessity != "optional"}
		out.Items[i] = Decision{ID: id, StartByte: f.Start, EndByte: f.End, Status: "blocked", Reason: "unavailable"}
	}
	for _, fact := range plan.Facts {
		i, ok := positions[fact.Item.String()]
		if !ok || fact.Term == "" || items[i].Term != "" || fact.Negative != in.Active[i].Negative ||
			len(fact.Term) > 128 || len(fact.Unit) > 128 || len(fact.Value) > 128 || len(fact.DependsOn) > len(items) {
			return nil, ErrBinding
		}
		item := &items[i]
		item.Term, item.Value, item.Unit = fact.Term, fact.Value, fact.Unit
		for _, dep := range fact.DependsOn {
			if slices.Contains(item.DependsOn, dep.String()) {
				return nil, ErrBinding
			}
			item.DependsOn = append(item.DependsOn, dep.String())
		}
		if len(fact.DependsOn) > 0 {
			if out.Dependencies == nil {
				out.Dependencies = make(map[uuid.UUID][]uuid.UUID)
			}
			out.Dependencies[fact.Item] = slices.Clone(fact.DependsOn)
		}
		d := &out.Items[i]
		d.Status, d.Reason, d.Level = assess(*item, terms[item.Term])
	}

	if err := validateReaders(items, positions, nodes, plan, terms, out); err != nil {
		return nil, err
	}
	if err := dependencies(items, positions, out.Items); err != nil {
		return nil, err
	}
	return bindSteps(in, nodes, plan, items, positions, out)
}

func validateReaders(items []requirement, positions map[string]int, nodes []Node, plan BindingPlan, terms map[string]term, out *BoundCoverage) error {
	// A supported term without a matching reader on this plan is not covered.
	used := map[string]bool{}
	seenNodes := map[string]bool{}
	for i, step := range plan.Steps {
		if step.Node == "" || seenNodes[step.Node] || step.Node != nodes[i].ID || len(step.Uses) > len(items) {
			return ErrBinding
		}
		seenNodes[step.Node] = true
		local := map[string]bool{}
		for _, use := range step.Uses {
			id := use.Item.String()
			pos, ok := positions[id]
			if !ok || local[id] || use.ValueHash != "" || (use.Output != "" && !validOutput(use.Output)) {
				return ErrBinding
			}
			b := terms[items[pos].Term].Binding
			if b == nil || use.Kind != b.Kind || use.Ref != b.Ref || use.Version != b.Version || use.Input != b.Input {
				return ErrBinding
			}
			local[id], used[id] = true, true
		}
	}
	for i, item := range items {
		if !used[item.ID] && out.Items[i].Status == "ready" {
			out.Items[i].Status, out.Items[i].Reason, out.Items[i].Level = "blocked", "unavailable", ""
		}
	}
	return nil
}

func bindSteps(in Intake, nodes []Node, plan BindingPlan, items []requirement, positions map[string]int, out *BoundCoverage) (*BoundCoverage, error) {
	required, ready := 0, 0
	previewSafe := true
	for i, d := range out.Items {
		out.Counts[d.Status]++
		if !items[i].Required || d.Status == "not_applicable" {
			continue
		}
		required++
		if d.Status == "ready" {
			ready++
			continue
		}
		f := in.Active[i]
		if f.Negative || f.Kind == "scope" || f.Kind == "filter" || f.Kind == "condition" ||
			d.Reason == "unavailable" || d.Reason == "denied" || d.Reason == "ambiguous" || d.Reason == "version_changed" {
			previewSafe = false
		}
	}
	out.RequiredCovered = required > 0 && required == ready

	// A required input must be handled in the same atomic consumer or in a
	// declared predecessor, never merely somewhere earlier in the proposal.
	available := make([]map[string]bool, len(nodes))
	for i, node := range nodes {
		step := plan.Steps[i]
		partial := !out.RequiredCovered
		allowed := len(step.Uses) > 0 && (!partial || (previewSafe && node.ReadOnly && step.IndependentPreview))
		available[i] = map[string]bool{}
		for j, dep := range node.DependsOn {
			if dep < 0 || dep >= i || slices.Contains(node.DependsOn[:j], dep) {
				return nil, ErrBinding
			}
			if !out.Steps[dep].Allowed {
				allowed = false
			}
			for id := range available[dep] {
				available[i][id] = true
			}
		}
		for _, use := range step.Uses {
			available[i][use.Item.String()] = true
		}
		for _, use := range step.Uses {
			pos := positions[use.Item.String()]
			if out.Items[pos].Status != "ready" {
				allowed = false
			}
			for _, dep := range items[pos].DependsOn {
				if out.Items[pos].Status == "ready" && !available[i][dep] {
					return nil, ErrBinding
				}
			}
		}
		uses := slices.Clone(step.Uses)
		for j, u := range uses {
			if u.Output != "" {
				uses[j].ValueHash = fingerprint(items[positions[u.Item.String()]].Value)
			}
		}
		out.Steps = append(out.Steps, BoundStep{Node: node.ID, Allowed: allowed, Preview: allowed && partial, Uses: uses})
	}
	return out, nil
}

// PriorityValue is a scoped policy input supplied by a domain adapter. A nil
// value means the rule applies but its data is missing. Inapplicable rules
// must be omitted, so a mandatory override cannot fall back to a default.
type PriorityValue[T comparable] struct {
	Priority int
	Value    *T
}

func ResolvePriority[T comparable](rules []PriorityValue[T]) (T, string) {
	var zero T
	if len(rules) == 0 {
		return zero, "missing_data"
	}
	highest := rules[0].Priority
	for _, r := range rules {
		highest = max(highest, r.Priority)
	}
	var selected *T
	missing := false
	for _, r := range rules {
		if r.Priority != highest {
			continue
		}
		if r.Value == nil {
			missing = true
			continue
		}
		if selected != nil && *selected != *r.Value {
			return zero, "conflict"
		}
		selected = r.Value
	}
	if missing || selected == nil {
		return zero, "missing_data"
	}
	return *selected, ""
}
