package requirements

import "github.com/google/uuid"

// Gap contains only ordinals within one assessment and a closed category.
type Gap struct {
	Number   int    `json:"number"`
	Category string `json:"category"`
	Requires []int  `json:"requires"`
	Affected int    `json:"affected"`
}

func disposition(d Decision) string {
	switch d.Reason {
	case "denied":
		return "access"
	case "missing_data":
		return "data"
	case "conflict":
		return "conflict"
	case "dependency":
		return "dependency"
	case "version_changed":
		return "version"
	case "unsupported_value":
		return "unsupported"
	case "missing_consumer":
		switch d.Level {
		case "L2":
			return "field"
		case "L3":
			return "rule"
		case "L4":
			return "object"
		case "L5":
			return "capability"
		}
	}
	if d.Status == "needs_input" {
		return "input"
	}
	return "unavailable"
}

// RedactedGaps counts distinct downstream requirements, excluding withdrawn
// and inapplicable items. Missing routes do not establish a capability gap.
func RedactedGaps(in Intake, c *BoundCoverage) []Gap {
	if c == nil || len(c.Items) != len(in.Active) || len(c.Items) > 64 {
		return nil
	}
	numbers := map[uuid.UUID]int{}
	for i, f := range in.Active {
		if f.ID == uuid.Nil || numbers[f.ID] != 0 || c.Items[i].ID != f.ID.String() {
			return nil
		}
		numbers[f.ID] = i + 1
	}
	downstream := map[int][]int{}
	parents := map[int][]int{}
	for i, f := range in.Active {
		for _, dep := range c.Dependencies[f.ID] {
			n := numbers[dep]
			if n == 0 || n == i+1 {
				return nil
			}
			downstream[n] = append(downstream[n], i+1)
			parents[i+1] = append(parents[i+1], n)
		}
	}
	var gaps []Gap
	for i, d := range c.Items {
		if d.Status == "ready" || d.Status == "not_applicable" {
			continue
		}
		n := i + 1
		seen := map[int]bool{n: true}
		todo := []int{n}
		for len(todo) > 0 {
			next := todo[0]
			todo = todo[1:]
			for _, child := range downstream[next] {
				if !seen[child] && c.Items[child-1].Status != "not_applicable" {
					seen[child] = true
					todo = append(todo, child)
				}
			}
		}
		gaps = append(gaps, Gap{Number: n, Category: disposition(d), Requires: append([]int{}, parents[n]...), Affected: len(seen) - 1})
	}
	return gaps
}
