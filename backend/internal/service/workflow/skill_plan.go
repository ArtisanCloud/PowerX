package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

// A plan is compiled only from the stored definition. Runtime values never
// select a Skill, agent, revision, field path or expression.
const SkillPlanSchema = "powerx.workflow-skill-plan/v1"

type Quantity struct {
	Unit  string `json:"unit"`
	Scope string `json:"scope"`
}

type inputLink struct {
	From string `json:"from"`
	Quantity
}

type outputLink struct {
	Alias string `json:"as"`
	Quantity
}

type planCondition struct {
	Field    string `json:"field"`
	Operator string `json:"op"`
	Value    string `json:"value"`
}

type planOptions struct {
	Schema    string         `json:"schema"`
	TimeoutMS int            `json:"timeout_ms"`
	When      *planCondition `json:"when,omitempty"`
}

type PlanSource struct {
	Skill    string
	Revision uuid.UUID
	Outputs  map[string]string // public alias to tool field
}

type SkillPlanTask struct {
	schemas.PlanTask
	Inputs, Outputs map[string]Quantity
	Aliases         map[string]string
	Sources         map[string]PlanSource
	Timeout         time.Duration
	when            *planCondition
}

var (
	errPlan   = errors.New("workflow.skill_plan_invalid")
	fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	stepName  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)
	planRef   = regexp.MustCompile(`^\{\{task\.([a-zA-Z0-9_-]{1,80})\.output\.([a-z][a-z0-9_]{0,63})\}\}$`)
	decimal   = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)
)

func (q Quantity) valid() bool {
	return len(q.Unit) <= 80 && len(q.Scope) <= 256 && strings.TrimSpace(q.Unit) != "" && strings.TrimSpace(q.Scope) != ""
}

func (p *SkillPlanTask) Applies(values map[string]any) (bool, error) {
	if p.when == nil {
		return true, nil
	}
	value, ok := values[p.when.Field].(json.Number)
	if !ok || len(value) > 80 || !decimal.MatchString(string(value)) {
		return false, errPlan
	}
	left, _ := new(big.Rat).SetString(string(value))
	right, _ := new(big.Rat).SetString(p.when.Value)
	cmp := left.Cmp(right)
	switch p.when.Operator {
	case "lt":
		return cmp < 0, nil
	case "gt":
		return cmp > 0, nil
	case "eq":
		return cmp == 0, nil
	}
	return false, errPlan
}

func decodePlanField(v any, dst any) bool {
	b, err := json.Marshal(v)
	return err == nil && utils.DecodeStrictJSON(b, dst) == nil
}

func compileSkillTask(step StepDefinition, target SkillScope) (*SkillPlanTask, error) {
	var opts planOptions
	if !decodePlanField(step.Config["skill_plan"], &opts) || opts.Schema != SkillPlanSchema || opts.TimeoutMS < 1 || opts.TimeoutMS > 300000 ||
		len(step.InputMapping) == 0 || len(step.InputMapping) > 32 || len(step.OutputMapping) == 0 || len(step.OutputMapping) > 32 {
		return nil, errPlan
	}
	task := &SkillPlanTask{
		PlanTask: schemas.PlanTask{TaskID: step.ID, NodeKind: "skill", NodeRef: configString(step.Config, "skill_id"), AgentID: target.Agent.String(), DependsOn: step.DependsOn, ParamRefs: map[string]string{}},
		Inputs:   map[string]Quantity{}, Outputs: map[string]Quantity{}, Aliases: map[string]string{}, Sources: map[string]PlanSource{},
		Timeout: time.Duration(opts.TimeoutMS) * time.Millisecond, when: opts.When,
	}
	for key, raw := range step.InputMapping {
		var link inputLink
		if !fieldName.MatchString(key) || !decodePlanField(raw, &link) || !link.valid() || !planRef.MatchString(link.From) {
			return nil, errPlan
		}
		task.Inputs[key] = link.Quantity
		task.ParamRefs[key] = link.From
	}
	for key, raw := range step.OutputMapping {
		var link outputLink
		if !fieldName.MatchString(key) || !decodePlanField(raw, &link) || !link.valid() || !fieldName.MatchString(link.Alias) || task.Aliases[link.Alias] != "" {
			return nil, errPlan
		}
		task.Outputs[key] = link.Quantity
		task.Aliases[link.Alias] = key
	}
	if c := opts.When; c != nil && (task.ParamRefs[c.Field] == "" || !slices.Contains([]string{"lt", "eq", "gt"}, c.Operator) || len(c.Value) > 80 || !decimal.MatchString(c.Value)) {
		return nil, errPlan
	}
	return task, nil
}

// Both directions of each edge must agree. Otherwise scheduling from NextStepIDs
// could omit a dependency or start a disconnected root.
func compileSkillPlan(v *ValidationResult) error {
	for _, step := range v.Steps {
		if _, exists := step.Config["skill_plan"]; exists {
			v.skillPlan = true
		}
	}
	if !v.skillPlan {
		return nil
	}
	if len(v.Steps) > 66 || len(v.StartStepIDs) != 1 {
		return errPlan
	}
	targets := map[string]SkillScope{}
	var agent uuid.UUID
	for i, step := range v.Steps {
		if !stepName.MatchString(step.ID) || step.Type != "system" || step.Compensatable {
			return errPlan
		}
		for _, parent := range step.DependsOn {
			if !slices.Contains(v.StepIndex[parent].NextStepIDs, step.ID) {
				return errPlan
			}
		}
		for _, child := range step.NextStepIDs {
			if !slices.Contains(v.StepIndex[child].DependsOn, step.ID) {
				return errPlan
			}
		}
		if step.NodeKind != "workflow.end" && len(step.NextStepIDs) == 0 {
			return errPlan
		}
		switch step.NodeKind {
		case "input.capture", "workflow.end":
			if step.NodeKind == "workflow.end" && slices.Contains(step.DependsOn, v.StartStepIDs[0]) {
				return errPlan
			}
			if _, ok := step.Config["skill_plan"]; ok || len(step.InputMapping)+len(step.OutputMapping) != 0 {
				return errPlan
			}
		case "skill.invoke":
			target, err := skillTarget(step)
			if err != nil {
				return err
			}
			if agent != uuid.Nil && agent != target.Agent {
				return errPlan
			}
			agent = target.Agent
			targets[step.ID] = target
			task, err := compileSkillTask(step, target)
			if err != nil {
				return fmt.Errorf("%w: %s", err, step.ID)
			}
			step.plan = task
			v.Steps[i] = step
			v.StepIndex[step.ID] = step
		default:
			return errPlan
		}
	}
	if len(targets) == 0 {
		return errPlan
	}
	captured := map[string]Quantity{}
	for _, step := range v.Steps {
		task := step.plan
		if task == nil {
			continue
		}
		for key, ref := range task.ParamRefs {
			parts := planRef.FindStringSubmatch(ref)
			id, alias := parts[1], parts[2]
			if !slices.Contains(task.DependsOn, id) {
				return errPlan
			}
			parent := v.StepIndex[id]
			if parent.NodeKind == "input.capture" {
				if previous, found := captured[alias]; found && previous != task.Inputs[key] {
					return errPlan
				}
				captured[alias] = task.Inputs[key]
				task.Sources[id] = PlanSource{}
				continue
			}
			if parent.plan == nil {
				return errPlan
			}
			field := parent.plan.Aliases[alias]
			if field == "" || parent.plan.Outputs[field] != task.Inputs[key] {
				return errors.New("workflow.skill_plan_quantity_mismatch")
			}
			task.Sources[id] = PlanSource{Skill: parent.plan.NodeRef, Revision: targets[id].Revision, Outputs: parent.plan.Aliases}
		}
		if len(task.Sources) != len(task.DependsOn) {
			return errPlan
		}
	}
	return nil
}
