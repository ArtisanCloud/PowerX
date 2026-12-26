package routing

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Goal 来自 Core 对当前子目标的可信快照。Action 为空时按自然语言入口检查。
// Minimum 是平台、租户、Agent 和业务对象等额外限制的保守上界。
type Goal struct {
	RouteID       string
	Action        string
	TargetVersion string
	Minimum       Policy
	Scope         EvidenceScope
	Evidence      *Evidence
	Now           time.Time
}

// EvidenceScope 绑定一次调用及其业务对象。无对象的判断不携带对象版本。
type EvidenceScope struct {
	TenantUUID     uuid.UUID
	InvocationUUID uuid.UUID
	ObjectUUID     uuid.UUID
	ObjectVersion  string
}

// Evidence 由可信回执提供。超时、缺失或失败的调用不能构造成功证据。
type Evidence struct {
	Scope        EvidenceScope
	CapabilityID string
	Version      string
	Result       ResolverResult
	ExpiresAt    time.Time
}

// CheckDecision 对照预检快照验证决定。非 selected 结果只能用于展示或澄清。
func (s *Snapshot) CheckDecision(raw []byte, goal Goal) (*Decision, error) {
	d, err := DecodeDecision(raw)
	if err != nil {
		return nil, err
	}
	if s == nil || s.revision == 0 {
		return nil, fmt.Errorf("routing.missing_snapshot")
	}
	if d.Outcome == "blocked" {
		return d, nil
	}
	r, found := s.routes[goal.RouteID]
	if goal.Action != "" && (!found || !slices.Contains(r.Actions, goal.Action)) {
		return nil, fmt.Errorf("routing.unknown_action")
	}
	if d.Outcome == "no_match" && (goal.Action != "" || goal.RouteID != "") {
		return nil, fmt.Errorf("routing.invalid_no_match")
	}
	if d.Outcome != "selected" {
		return d, nil
	}
	if !found || d.RouteID != goal.RouteID || d.Revision != s.revision || d.Category != r.Category {
		return nil, fmt.Errorf("routing.snapshot_mismatch")
	}
	if goal.Action == "" && len(r.Examples) == 0 {
		return nil, fmt.Errorf("routing.action_only")
	}
	if r.Resolver != nil {
		if err := r.checkResolver(d, goal); err != nil {
			return nil, err
		}
	} else if d.ResolverResult != nil || *d.Target != *r.Target {
		return nil, fmt.Errorf("routing.static_mismatch")
	}
	b, bound := r.targets[*d.Target]
	if !bound || b.Version != goal.TargetVersion {
		return nil, fmt.Errorf("routing.target_version")
	}
	expected, err := MergePolicies(b.Policy, goal.Minimum)
	if err != nil {
		return nil, err
	}
	if err := r.rule.check(expected); err != nil {
		return nil, err
	}
	if *d.Policy != expected {
		return nil, fmt.Errorf("routing.policy_mismatch")
	}
	return d, nil
}

func (r checkedRoute) checkResolver(d *Decision, goal Goal) error {
	result := d.ResolverResult
	if result == nil {
		return fmt.Errorf("routing.missing_result")
	}
	target, ok := r.Resolver.Choices[result.Choice]
	if !ok || *d.Target != target {
		return fmt.Errorf("routing.choice_mismatch")
	}
	scope, ev := goal.Scope, goal.Evidence
	if scope.TenantUUID == uuid.Nil || scope.InvocationUUID == uuid.Nil ||
		strings.TrimSpace(scope.ObjectVersion) != scope.ObjectVersion ||
		(scope.ObjectUUID == uuid.Nil) != (scope.ObjectVersion == "") ||
		ev == nil || ev.Scope != scope || ev.CapabilityID != r.Resolver.CapabilityID ||
		ev.Version != r.resolverVersion || ev.Result != *result ||
		result.EvidenceRef == uuid.Nil.String() || goal.Now.IsZero() || !goal.Now.Before(ev.ExpiresAt) {
		return fmt.Errorf("routing.invalid_evidence")
	}
	return nil
}
