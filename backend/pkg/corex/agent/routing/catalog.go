package routing

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// DefinitionView contains copies only. Neither model output nor a modified
// view can alter a validated package or its execution snapshot.
type DefinitionView struct {
	ID, Category, Description string
	Actions, Examples         []string
	Target                    Target
	ResolverID                string
	Choices                   map[string]Target
}

func (p *Package) Namespace() string { return p.doc.Namespace }

func (p *Package) Definitions() []DefinitionView {
	out := make([]DefinitionView, 0, len(p.doc.Routes))
	for _, r := range p.doc.Routes {
		view := DefinitionView{ID: r.ID, Category: r.Category, Description: r.Description,
			Actions: slices.Clone(r.Actions), Examples: slices.Clone(r.Examples)}
		if r.Target != nil {
			view.Target = *r.Target
		} else {
			view.ResolverID = r.Resolver.CapabilityID
			view.Choices = maps.Clone(r.Resolver.Choices)
		}
		out = append(out, view)
	}
	return out
}

func (p *Package) Dependencies() []Target {
	seen := make(map[Target]bool)
	for _, r := range p.Definitions() {
		if r.ResolverID == "" {
			seen[r.Target] = true
			continue
		}
		seen[Target{Type: "capability", ID: r.ResolverID}] = true
		for _, t := range r.Choices {
			seen[t] = true
		}
	}
	out := slices.Collect(maps.Keys(seen))
	slices.SortFunc(out, func(a, b Target) int {
		return strings.Compare(a.Type+":"+a.ID, b.Type+":"+b.ID)
	})
	return out
}

// Select derives all executable fields from the snapshot, then verifies the
// full transport contract including the independent resolver receipt.
func (s *Snapshot) Select(goal Goal, result *ResolverResult) (*Decision, error) {
	if s == nil {
		return nil, fmt.Errorf("routing.missing_snapshot")
	}
	r, ok := s.routes[goal.RouteID]
	if !ok {
		return nil, fmt.Errorf("routing.unknown_route")
	}
	var target Target
	if result == nil && r.Target != nil {
		target = *r.Target
	} else if result != nil && r.Resolver != nil {
		target, ok = r.Resolver.Choices[result.Choice]
		if !ok {
			return nil, fmt.Errorf("routing.unknown_choice")
		}
	} else {
		return nil, fmt.Errorf("routing.resolver_mismatch")
	}
	minimum, err := MergePolicies(r.targets[target].Policy, goal.Minimum)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(Decision{ContractVersion: 1, Outcome: "selected", ReasonCode: "routing.selected",
		RouteID: goal.RouteID, Revision: s.revision, Category: r.Category, Target: &target, Policy: &minimum, ResolverResult: result})
	if err != nil {
		return nil, err
	}
	return s.CheckDecision(raw, goal)
}
