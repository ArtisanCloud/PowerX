package requirements

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ExecutionScope is reconstructed from the admitted plan, never from a model
// response or the attestation being checked.
type ExecutionScope struct {
	Tenant, Agent, Session, Run, PlanRevision, Snapshot, Task, Plan uuid.UUID
	Env, ActorHash                                                  string
	Revision                                                        int64
}

// Attempt binds the immutable dispatch to the actual business receipt. The
// method digest pins the installed implementation and its reviewed contract.
type Attempt struct {
	ExecutionScope
	Step, MethodHash, InputHash, OutputHash string
	AttemptID, Operation, Receipt, Object   uuid.UUID
	ObjectVersion                           string
}

// FieldProof 将一次实际读取和交付结论关联到已绑定的字段。
type FieldProof struct {
	Reader         Use
	Usage, Outcome string
}

// Proof 只接受受控求值或独立核验过的领域证据。成功码和请求回显都不能构造证明。
type Proof struct {
	Attempt
	ID                  uuid.UUID
	IssuedAt, ExpiresAt time.Time
	Fields              []FieldProof
	Metric              *Metric
}

// CheckedStep is private to the task receipt. No raw input, provider text or
// unrecognized evidence is copied into it.
type CheckedStep struct {
	Attempt
	ProofID                        uuid.UUID
	CheckedAt, IssuedAt, ExpiresAt time.Time
	Fields                         []FieldCheck
	Metric                         *Metric `json:",omitempty"`
}

// FieldCheck 中的 Passed 只表示调用输入包含字段，实际使用由 Usage 表示。
type FieldCheck struct {
	Item           uuid.UUID
	Passed         bool
	Usage, Outcome string
}

var (
	fieldPath  = regexp.MustCompile(`^(/[A-Za-z_][A-Za-z0-9_]*)+$`)
	sha256Text = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func validOutput(path string) bool { return len(path) <= 256 && fieldPath.MatchString(path) }

// The consumer contract only permits named object members, no array indexes,
// escaped segments, wildcards or implicit defaults.
func member(data map[string]any, path string) any {
	if !validOutput(path) {
		return nil
	}
	var v any = data
	for _, k := range strings.Split(path[1:], "/") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[k]
	}
	return v
}

func hashJSON(data map[string]any) string {
	raw, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	return fingerprint(string(raw))
}

func (s ExecutionScope) valid() bool {
	return s.Tenant != uuid.Nil && s.Agent != uuid.Nil && s.Session != uuid.Nil && s.Run != uuid.Nil &&
		s.PlanRevision != uuid.Nil && s.Snapshot != uuid.Nil && s.Task != uuid.Nil && s.Plan != uuid.Nil &&
		s.Env != "" && sha256Text.MatchString(s.ActorHash) && s.Revision > 0
}

func (a Attempt) valid() bool {
	return a.ExecutionScope.valid() && a.AttemptID != uuid.Nil && a.Operation != uuid.Nil && a.Receipt != uuid.Nil &&
		a.Step != "" && sha256Text.MatchString(a.MethodHash) && sha256Text.MatchString(a.InputHash) &&
		sha256Text.MatchString(a.OutputHash) && (a.Object == uuid.Nil) == (a.ObjectVersion == "")
}

func matchesValue(v any, hash string) bool {
	if s, ok := v.(string); ok {
		return fingerprint(s) == hash
	}
	switch v.(type) {
	case int, int64, float64, json.Number, bool:
		raw, err := json.Marshal(v)
		return err == nil && fingerprint(string(raw)) == hash
	}
	return false
}

func validConclusion(usage, outcome string) bool {
	return usage == "applied" && (outcome == "satisfied" || outcome == "unsatisfied" || outcome == "unverified") ||
		usage == "not_applied" && outcome == "unsatisfied"
}

// CheckStep takes Core's dispatch inputs and verified result independently of
// the usage proof. An incomplete proof may cover some but never all fields by
// inference. A duplicate or foreign field invalidates the entire attestation.
func CheckStep(step BoundStep, a Attempt, inputs, output map[string]any, started, now time.Time, proof *Proof) *CheckedStep {
	if !step.Allowed || a.Step != step.Node || !a.valid() || a.InputHash != hashJSON(inputs) ||
		a.OutputHash != hashJSON(output) || started.IsZero() || now.Before(started) {
		return nil
	}
	result := &CheckedStep{Attempt: a, CheckedAt: now}
	readers := map[uuid.UUID]Use{}
	for _, u := range step.Uses {
		readers[u.Item] = u
		result.Fields = append(result.Fields, FieldCheck{Item: u.Item, Passed: member(inputs, u.Input) != nil, Usage: "unverified", Outcome: "unverified"})
	}
	if proof == nil || proof.ID == uuid.Nil || proof.Attempt != a || len(proof.Fields) == 0 || len(proof.Fields) > len(readers) ||
		proof.IssuedAt.Before(started) || proof.IssuedAt.After(now) || !now.Before(proof.ExpiresAt) {
		return result
	}
	proofs := map[uuid.UUID]FieldProof{}
	for _, p := range proof.Fields {
		id := p.Reader.Item
		u, ok := readers[id]
		if _, dup := proofs[id]; dup || !ok || u != p.Reader || !validOutput(u.Output) ||
			!validConclusion(p.Usage, p.Outcome) {
			return result
		}
		proofs[id] = p
	}
	for i, f := range result.Fields {
		p, ok := proofs[f.Item]
		if !ok {
			continue
		}
		u := p.Reader
		if p.Usage == "applied" && (!matchesValue(member(inputs, u.Input), u.ValueHash) || member(output, u.Output) == nil) {
			continue
		}
		result.ProofID = proof.ID
		result.IssuedAt, result.ExpiresAt = proof.IssuedAt, proof.ExpiresAt
		result.Fields[i].Usage, result.Fields[i].Outcome = p.Usage, p.Outcome
	}
	if proof.Metric != nil && proof.Metric.matches(result.Fields, readers, output) {
		m := *proof.Metric
		result.Metric = &m
	}
	return result
}
