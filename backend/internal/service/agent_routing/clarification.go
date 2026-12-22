package agent_routing

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
)

func simpleRead(policy *r.Policy) bool {
	return policy != nil && policy.Effect == "read" && !policy.Confirmation && !policy.Approval
}

func resumableRead(opt option) bool {
	if opt.def.ResolverID != "" {
		return false
	}
	res, err := opt.target("")
	if err != nil || !simpleRead(&res.Binding.Policy) {
		return false
	}
	decision, err := opt.binding.snapshot.Select(r.Goal{RouteID: opt.ID, TargetVersion: res.Binding.Version,
		Minimum: opt.binding.constraints.Minimum, Now: time.Now().UTC()}, nil)
	return err == nil && decision != nil && simpleRead(decision.Policy)
}

var shortIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,119}$`)
var segmentedSPU = regexp.MustCompile(`^[A-Z]+([-_][A-Z]+)+$`)

func clarificationLiteral(text, name string) (string, bool) {
	value, named := strings.CutPrefix(text, name+"=")
	if named {
		value = strings.TrimSpace(value)
	}
	return value, named
}

// Accept one literal, never parse a command, an approval, a JSON object or
// arbitrary prose into arguments. Free text needs an explicit field name.
func clarificationValue(text, name string, field Field, isSPU bool) (any, bool) {
	value, named := clarificationLiteral(text, name)
	if value == "" || strings.ContainsAny(value, "\r\n\t") {
		return nil, false
	}
	switch field.Type {
	case "string":
		if isSPU {
			// A segmented catalog code such as PX-BAG-NAVY needs no digit.
			// A single word could be an acknowledgement, so require spu_code=.
			literal := shortIdentifier.MatchString(value) && (strings.ContainsAny(value, "0123456789") || segmentedSPU.MatchString(value))
			return value, spu.ValidCode(value) && (named || literal)
		}
		return value, named
	case "uuid":
		return value, true // validateInputs checks canonical form.
	case "number":
		var number float64
		ok := value != "null" && json.Unmarshal([]byte(value), &number) == nil
		return number, ok
	case "boolean":
		return value == "true", named && (value == "true" || value == "false")
	}
	return nil, false
}

// Only the immediately preceding routing plan can supply context. Its digest
// binds the missing field, old inputs, authenticated caller and route pin.
// Produce a new read proposal, never reuse an object, receipt or grant.
func (o *Router) continueRead(ctx context.Context, run Run, req Request, options []option, before uint64) ([]proposal, error) {
	text := strings.TrimSpace(req.Text)
	if req.Action != nil || text == "" || len(text) > 1152 || before == 0 ||
		(!strings.Contains(text, "=") && !shortIdentifier.MatchString(text) && !strings.HasPrefix(text, "-")) {
		return nil, nil
	}
	db := o.registry.db.WithContext(ctx)
	var row m.RoutingPlan
	result := db.Where("tenant_uuid = ? AND env = ? AND session_uuid = ? AND agent_uuid = ? AND subject = ? AND id < ?",
		run.Tenant, run.Env, run.Session, run.Agent, run.Subject, before).Order("id DESC").Limit(1).Find(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 || row.Status != "ready" || row.MessageUUID == run.Message || row.RunUUID == run.ID ||
		!time.Now().Before(row.Deadline) {
		return nil, nil
	}
	var goals []goal
	if json.Unmarshal(row.Goals, &goals) != nil || len(goals) != 1 {
		return nil, nil
	}
	g := goals[0]
	if g.ResumeRoute == "" || g.Action != "" || len(g.Missing) != 1 || g.Decision.Outcome != "clarify" ||
		(g.Decision.ReasonCode != "routing.missing_input" && g.Decision.ReasonCode != "routing.spu_code_required") {
		return nil, nil
	}
	previous := Run{Scope: run.Scope, ID: row.RunUUID, Revision: row.RevisionUUID, Snapshot: row.SnapshotUUID,
		Session: row.SessionUUID, Message: row.MessageUUID, Subject: row.Subject, Deadline: row.Deadline}
	task, err := findTask(db, previous, row.UUID, g, false)
	if err != nil {
		return nil, err
	}
	if task.Status != "clarify" || task.ReasonCode != g.Decision.ReasonCode || !time.Now().Before(task.ExpiresAt) {
		return nil, nil
	}
	for _, opt := range options {
		if opt.ID != g.ResumeRoute || opt.binding.pin != g.Pin || opt.activation != g.Activation || !resumableRead(opt) {
			continue
		}
		missing, err := validateInputs(opt.Fields, g.Inputs)
		if err != nil || !slices.Equal(missing, g.Missing) {
			return nil, nil
		}
		name := missing[0]
		value, ok := clarificationValue(text, name, opt.Fields[name], opt.def.Target.ID == spu.Read && name == "spu_code")
		if !ok {
			return nil, nil
		}
		inputs := maps.Clone(g.Inputs)
		if inputs == nil {
			inputs = map[string]any{}
		}
		inputs[name] = value
		if missing, err := validateInputs(opt.Fields, inputs); err == nil && len(missing) == 0 {
			return []proposal{{Routes: []string{opt.ID}, Inputs: inputs}}, nil
		}
	}
	return nil, nil
}
