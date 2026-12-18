package routing

import (
	"fmt"
	"slices"
	"strings"
)

// Catalog 由 Core 提供，只列出当前有效范围内已授权的引用。不得从插件包反序列化。
// Categories 包含平台根及获准引用的外部父级，Actions 保存其他生效绑定的动作归属。
type Catalog struct {
	Namespace       string
	Categories      map[string]CategoryRule
	Targets         map[Target]Binding
	Actions         map[string]string
	RevisionDigests map[int64]string
}

// CategoryRule 是已解析父链的最低要求和独立的只读限制。
type CategoryRule struct {
	Minimum  Policy
	ReadOnly bool
}

// Binding 固定授权资源的版本和实际策略。CanResolve 仅标记获准的非递归判断能力。
type Binding struct {
	Version    string
	Policy     Policy
	CanResolve bool
}

// Snapshot 是离线预检结果，不更新绑定，也不包含可直接调用的地址。
type Snapshot struct {
	revision int64
	routes   map[string]checkedRoute
}

type checkedRoute struct {
	route
	rule            CategoryRule
	resolverVersion string
	targets         map[Target]Binding
}

// MergePolicies 合并约束。授权拒绝、缺失授权与只读边界由调用方独立检查。
func MergePolicies(policies ...Policy) (Policy, error) {
	effects := []string{"none", "read", "write", "external"}
	risks := []string{"low", "medium", "high", "critical"}
	if len(policies) == 0 {
		return Policy{}, fmt.Errorf("routing.missing_policy")
	}
	var merged Policy
	var effect, risk int
	for _, p := range policies {
		e, r := slices.Index(effects, p.Effect), slices.Index(risks, p.Risk)
		if e < 0 || r < 0 {
			return Policy{}, fmt.Errorf("routing.unknown_policy")
		}
		effect, risk = max(effect, e), max(risk, r)
		merged.Confirmation = merged.Confirmation || p.Confirmation
		merged.Approval = merged.Approval || p.Approval
	}
	merged.Effect, merged.Risk = effects[effect], risks[risk]
	return merged, nil
}

func (rule CategoryRule) check(p Policy) error {
	if rule.ReadOnly && p.Effect != "none" && p.Effect != "read" {
		return fmt.Errorf("routing.read_only")
	}
	return nil
}

// Preflight 只读校验类型、归属、分类和所有可能的目标。失败时不返回部分结果。
func (p *Package) Preflight(c Catalog) (*Snapshot, error) {
	if p == nil || p.digest == "" || p.doc.Namespace != c.Namespace {
		return nil, fmt.Errorf("routing.namespace")
	}
	if prior, exists := c.RevisionDigests[p.doc.Revision]; exists && prior != p.digest {
		return nil, fmt.Errorf("routing.revision_conflict")
	}
	ids := make(map[string]bool)
	claim := func(id string) error {
		if !strings.HasPrefix(id, c.Namespace+".") {
			return fmt.Errorf("routing.namespace: %s", id)
		}
		if _, exists := c.Categories[id]; exists || ids[id] {
			return fmt.Errorf("routing.duplicate_id: %s", id)
		}
		ids[id] = true
		return nil
	}

	parents := make(map[string]string)
	for _, cat := range p.doc.Categories {
		if err := claim(cat.ID); err != nil {
			return nil, err
		}
		parents[cat.ID] = cat.Extends
	}
	// 即使当前没有路由使用该分类，也必须检查整个包的继承关系。
	rules := make(map[string]CategoryRule)
	for _, cat := range p.doc.Categories {
		id := cat.ID
		for depth := 0; ; depth++ {
			if depth > len(parents) {
				return nil, fmt.Errorf("routing.category_cycle: %s", id)
			}
			parent, local := parents[id]
			if local {
				id = parent
				continue
			}
			rule, ok := c.Categories[id]
			if !ok {
				return nil, fmt.Errorf("routing.unknown_parent: %s", id)
			}
			if _, err := MergePolicies(rule.Minimum); err != nil {
				return nil, err
			}
			if err := rule.check(rule.Minimum); err != nil {
				return nil, err
			}
			rules[cat.ID] = rule
			break
		}
	}

	s := &Snapshot{revision: p.doc.Revision, routes: make(map[string]checkedRoute)}
	for _, r := range p.doc.Routes {
		if err := claim(r.ID); err != nil {
			return nil, err
		}
		rule, ok := rules[r.Category]
		if !ok {
			rule, ok = c.Categories[r.Category]
		}
		if !ok {
			return nil, fmt.Errorf("routing.unknown_category: %s", r.Category)
		}
		for _, action := range r.Actions {
			if err := claim(action); err != nil {
				return nil, err
			}
			if owner, exists := c.Actions[action]; exists && owner != r.ID {
				return nil, fmt.Errorf("routing.action_conflict: %s", action)
			}
		}
		checked := checkedRoute{route: r, rule: rule, targets: make(map[Target]Binding)}
		if r.Target != nil {
			if err := checked.bind(*r.Target, c); err != nil {
				return nil, err
			}
		} else {
			b := c.Targets[Target{Type: "capability", ID: r.Resolver.CapabilityID}]
			if !b.CanResolve || b.Policy.Effect != "read" || b.Policy.Approval || b.Policy.Confirmation || strings.TrimSpace(b.Version) == "" {
				return nil, fmt.Errorf("routing.invalid_resolver: %s", r.ID)
			}
			if _, err := MergePolicies(b.Policy); err != nil {
				return nil, err
			}
			checked.resolverVersion = b.Version
			for _, target := range r.Resolver.Choices {
				if err := checked.bind(target, c); err != nil {
					return nil, err
				}
			}
		}
		s.routes[r.ID] = checked
	}
	return s, nil
}

func (r *checkedRoute) bind(t Target, c Catalog) error {
	b, ok := c.Targets[t]
	if !ok || b.CanResolve || strings.TrimSpace(b.Version) == "" {
		return fmt.Errorf("routing.unavailable_target: %s", r.ID)
	}
	minimum, err := MergePolicies(r.rule.Minimum, r.Policy, b.Policy)
	if err != nil {
		return err
	}
	if err := r.rule.check(minimum); err != nil {
		return err
	}
	b.Policy = minimum
	r.targets[t] = b
	return nil
}
