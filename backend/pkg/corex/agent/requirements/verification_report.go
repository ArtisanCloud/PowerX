package requirements

import (
	"math/big"
	"regexp"
	"slices"

	"github.com/google/uuid"
)

// Verification is the frozen powerx.coverage-verification/v1 record.
type Verification struct {
	Schema       string      `json:"schema"`
	Task         uuid.UUID   `json:"task"`
	Revision     int64       `json:"revision"`
	Source       uuid.UUID   `json:"source"`
	Snapshot     uuid.UUID   `json:"snapshot"`
	Item         uuid.UUID   `json:"item"`
	Run          uuid.UUID   `json:"run"`
	PlanRevision uuid.UUID   `json:"plan_revision"`
	Usage        string      `json:"usage"`
	Outcome      string      `json:"outcome"`
	Evidence     []uuid.UUID `json:"evidence,omitempty"`
}

// VerificationReport 按修订内有效需求计数，保留必要项的整体交付结论。
type VerificationReport struct {
	Items             []Verification
	Counts            map[string]int
	RequiredSatisfied bool
}

// Summarize accepts only checked task records from the same authenticated
// revision. A missing executed step is unknown. A blocked plan is positive
// evidence that the blocked reader did not run.
func Summarize(in Intake, c *BoundCoverage, scope ExecutionScope, checks ...*CheckedStep) (*VerificationReport, error) {
	if c == nil || !scope.valid() || in.Schema != IntakeSchema || scope.Task != in.Task || scope.Revision != in.Revision ||
		scope.Snapshot != c.Snapshot || scope.Plan != in.Plan || len(in.Active) == 0 || len(c.Items) != len(in.Active) ||
		len(checks) > len(c.Steps) {
		return nil, ErrBinding
	}
	steps := map[string]BoundStep{}
	for _, s := range c.Steps {
		steps[s.Node] = s
	}
	seen := map[uuid.UUID]bool{}
	byNode := map[string]*CheckedStep{}
	for _, v := range checks {
		if v == nil || v.ExecutionScope != scope || !v.Attempt.valid() || byNode[v.Step] != nil {
			return nil, ErrBinding
		}
		step := steps[v.Step]
		if !step.Allowed || len(v.Fields) != len(step.Uses) || v.CheckedAt.IsZero() {
			return nil, ErrBinding
		}
		// Judge expiry at the original check, never renew an old proof on replay.
		if v.ProofID != uuid.Nil && (v.IssuedAt.IsZero() || v.IssuedAt.After(v.CheckedAt) || !v.CheckedAt.Before(v.ExpiresAt)) {
			return nil, ErrBinding
		}
		for j, f := range v.Fields {
			u := step.Uses[j]
			if f.Item != u.Item {
				return nil, ErrBinding
			}
			if f.Usage == "unverified" && f.Outcome == "unverified" {
				continue
			}
			if v.ProofID == uuid.Nil || !validOutput(u.Output) || !validConclusion(f.Usage, f.Outcome) || f.Usage == "applied" && !f.Passed {
				return nil, ErrBinding
			}
		}
		for _, id := range []uuid.UUID{v.AttemptID, v.Operation, v.Receipt, v.ProofID} {
			if id == uuid.Nil {
				continue
			}
			if seen[id] {
				return nil, ErrBinding
			}
			seen[id] = true
		}
		byNode[v.Step] = v
	}
	report := &VerificationReport{Counts: map[string]int{}}
	// Reuse the preflight dependency traversal for the delivery check.
	// Actual use remains independently attributable even if an upstream
	// requirement could not be verified.
	positions := make(map[string]int, len(in.Active))
	items := make([]requirement, len(in.Active))
	decisions := make([]Decision, len(in.Active))
	for i, f := range in.Active {
		d := c.Items[i]
		if d.ID != f.ID.String() || f.Message == uuid.Nil {
			return nil, ErrBinding
		}
		item := Verification{Schema: "powerx.coverage-verification/v1", Task: in.Task, Revision: in.Revision, Source: f.Message, Snapshot: c.Snapshot, Item: f.ID, Run: scope.Run, PlanRevision: scope.PlanRevision}
		if d.Status == "not_applicable" {
			item.Usage, item.Outcome, item.Evidence = "not_applicable", "not_applicable", []uuid.UUID{in.Plan}
		} else {
			for _, step := range c.Steps {
				for j, u := range step.Uses {
					if u.Item != f.ID {
						continue
					}
					if !step.Allowed {
						item.merge("not_applied", "unsatisfied", in.Plan)
						continue
					}
					v := byNode[step.Node]
					if v == nil || v.ProofID == uuid.Nil {
						item.merge("unverified", "unverified", uuid.Nil)
						continue
					}
					field := v.Fields[j]
					item.merge(field.Usage, field.Outcome, v.ProofID)
				}
			}
			if item.Usage == "" {
				if d.Status == "ready" {
					return nil, ErrBinding
				}
				item.merge("not_applied", "unsatisfied", in.Plan)
			}
		}
		if _, dup := positions[d.ID]; dup {
			return nil, ErrBinding
		}
		positions[d.ID] = i
		for _, id := range c.Dependencies[f.ID] {
			items[i].DependsOn = append(items[i].DependsOn, id.String())
		}
		decisions[i].Status = item.Outcome
		if item.Outcome == "satisfied" {
			decisions[i].Status = "ready"
		}
		report.Items = append(report.Items, item)
	}
	if err := dependencies(items, positions, decisions); err != nil {
		return nil, err
	}
	required, satisfied := 0, 0
	for i, d := range decisions {
		item := &report.Items[i]
		if item.Outcome == "satisfied" && d.Status != "ready" {
			item.Outcome = "unverified"
		}
		if in.Active[i].Necessity != "optional" && item.Outcome != "not_applicable" {
			required++
			if item.Outcome == "satisfied" {
				satisfied++
			}
		}
		report.Counts[item.Outcome]++
	}
	report.RequiredSatisfied = required > 0 && required == satisfied
	return report, nil
}

// Mixed or incomplete use cannot support an unqualified "applied".
func (v *Verification) merge(usage, outcome string, id uuid.UUID) {
	if id != uuid.Nil && usage != "unverified" && !slices.Contains(v.Evidence, id) {
		v.Evidence = append(v.Evidence, id)
	}
	if v.Usage == "" {
		v.Usage, v.Outcome = usage, outcome
		return
	}
	if v.Usage != usage {
		v.Usage = "unverified"
	}
	if v.Outcome == "unsatisfied" || outcome == "unsatisfied" {
		v.Outcome = "unsatisfied"
	} else if v.Outcome != outcome || v.Usage != "applied" {
		v.Outcome = "unverified"
	}
}

// Metric is a fixed-point output. ControlsHash covers the dataset, statistical
// definition and all fixed experiment settings, excluding the treatment.
type Metric struct {
	Output, Unit, ControlsHash string
	Value                      int64
	BaselineReceipt            uuid.UUID
}

var metricUnit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

func (m Metric) matches(fields []FieldCheck, readers map[uuid.UUID]Use, output map[string]any) bool {
	if !sha256Text.MatchString(m.ControlsHash) || !metricUnit.MatchString(m.Unit) || len(fields) == 0 ||
		member(output, m.Output) != m.Value {
		return false
	}
	for _, f := range fields {
		if f.Usage != "applied" || f.Outcome != "satisfied" || readers[f.Item].Output != m.Output {
			return false
		}
	}
	return true
}

// Difference reports a joint contrast, never a causal attribution to a single
// parameter. Zero with ok=true is distinct from "no comparable baseline".
func Difference(base, trial *CheckedStep) (delta int64, ok bool) {
	if base == nil || trial == nil || base.Metric == nil || trial.Metric == nil ||
		base.ProofID == uuid.Nil || trial.ProofID == uuid.Nil || base.ProofID == trial.ProofID ||
		!base.Attempt.valid() || !trial.Attempt.valid() || base.Run == trial.Run || base.AttemptID == trial.AttemptID ||
		base.Operation == trial.Operation || base.Receipt == trial.Receipt || base.Tenant != trial.Tenant ||
		base.Env != trial.Env || base.Agent != trial.Agent || base.Session != trial.Session || base.ActorHash != trial.ActorHash ||
		base.Object != trial.Object || base.ObjectVersion != trial.ObjectVersion || base.MethodHash != trial.MethodHash ||
		base.Metric.BaselineReceipt != uuid.Nil || trial.Metric.BaselineReceipt != base.Receipt ||
		base.Metric.Output != trial.Metric.Output || base.Metric.Unit != trial.Metric.Unit ||
		base.Metric.ControlsHash != trial.Metric.ControlsHash {
		return 0, false
	}
	d := new(big.Int).Sub(big.NewInt(trial.Metric.Value), big.NewInt(base.Metric.Value))
	if !d.IsInt64() {
		return 0, false
	}
	return d.Int64(), true
}
