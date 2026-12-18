package routing

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var (
	query   = Target{"skill", "com.example.craft.sample-query"}
	change  = Target{"skill", "com.example.craft.change-request"}
	review  = Target{"workflow", "com.example.craft.review-request"}
	resolve = Target{"capability", "com.example.craft.change.resolve"}
	none    = Policy{Effect: "none", Risk: "low"}
	read    = Policy{Effect: "read", Risk: "low"}
	write   = Policy{Effect: "write", Risk: "medium", Confirmation: true}
	high    = Policy{Effect: "write", Risk: "high", Approval: true}
)

func catalog() Catalog {
	return Catalog{
		Namespace: "com.example.craft",
		Categories: map[string]CategoryRule{
			"fact_query":            {Minimum: read, ReadOnly: true},
			"collaboration_request": {Minimum: none},
		},
		Targets: map[Target]Binding{
			query:   {Version: "v1", Policy: read},
			change:  {Version: "v1", Policy: write},
			review:  {Version: "v2", Policy: high},
			resolve: {Version: "v3", Policy: read, CanResolve: true},
		},
	}
}

func TestRevisionIntegrity(t *testing.T) {
	p := craft(t)
	c := catalog()
	c.RevisionDigests = map[int64]string{7: p.Digest()}
	c.Actions = map[string]string{"com.example.craft.progress.open": "com.example.craft.progress"}
	old, err := p.Preflight(c)
	require.NoError(t, err)
	require.Equal(t, int64(7), p.Revision())

	// 与原 YAML 同值的 JSON 改变字段顺序，幂等预检仍然成功。
	wire := string(encode(t, p.doc))
	wire = strings.Replace(wire, `"api_version":"powerx.routing/v1","namespace":"com.example.craft"`,
		`"namespace": "com.example.craft", "api_version": "powerx.routing/v1"`, 1)
	same, err := DecodePackageJSON([]byte(wire))
	require.NoError(t, err)
	require.Equal(t, p.Digest(), same.Digest())
	_, err = same.Preflight(c)
	require.NoError(t, err)

	doc := same.doc
	doc.Routes[0], doc.Routes[1] = doc.Routes[1], doc.Routes[0]
	other, err := DecodePackageJSON(encode(t, doc))
	require.NoError(t, err)
	require.NotEqual(t, p.Digest(), other.Digest())
	rejected, err := other.Preflight(c)
	require.ErrorContains(t, err, "routing.revision_conflict")
	require.Nil(t, rejected)
	require.Equal(t, p.Digest(), c.RevisionDigests[7])
	require.Len(t, old.routes, 2)

	doc.Revision = 8
	next, err := DecodePackageJSON(encode(t, doc))
	require.NoError(t, err)
	_, err = next.Preflight(c)
	require.NoError(t, err)
	require.Equal(t, int64(7), old.revision)
	doc.Revision = 1 << 53
	large, err := DecodePackageJSON(encode(t, doc))
	require.NoError(t, err)
	doc.Revision++
	adjacent, err := DecodePackageJSON(encode(t, doc))
	require.NoError(t, err)
	require.NotEqual(t, large.Digest(), adjacent.Digest())
	limit, err := DecodePackageYAML([]byte(strings.Replace(craftYAML, "revision: 7", "revision: 9223372036854775807", 1)))
	require.NoError(t, err)
	require.Equal(t, int64(9223372036854775807), limit.Revision())
}

func TestExtensibleCategoriesAndTargets(t *testing.T) {
	c := catalog()
	c.Categories["new_root.v2"] = CategoryRule{Minimum: Policy{"read", "high", true, false}, ReadOnly: true}
	doc := craft(t).doc
	doc.Categories = append(doc.Categories,
		category{"com.example.craft.new-child_2", "com.example.craft.new-parent", "新子类"},
		category{"com.example.craft.new-parent", "new_root.v2", "新父类"})
	doc.Routes[0].Category = "com.example.craft.new-child_2"
	// 授权目录显式允许跨来源的版本化目标。开放分类不能扩展执行协议。
	for _, kind := range []string{"knowledge", "agent_handoff", "response", "capability", "skill", "workflow"} {
		t.Run(kind, func(t *testing.T) {
			target := Target{kind, "org.example.library.item-v2"}
			doc.Routes[0].Target = &target
			p, err := DecodePackageJSON(encode(t, doc))
			require.NoError(t, err)
			_, err = p.Preflight(c)
			require.ErrorContains(t, err, "unavailable_target")
			c.Targets[target] = Binding{Version: "v1", Policy: read}
			s, err := p.Preflight(c)
			require.NoError(t, err)
			b := s.routes[doc.Routes[0].ID].targets[target]
			require.Equal(t, Policy{"read", "high", true, false}, b.Policy)
			c.Targets[target] = Binding{Version: "v1", Policy: write}
			_, err = p.Preflight(c)
			require.ErrorContains(t, err, "read_only")
			require.Equal(t, b, s.routes[doc.Routes[0].ID].targets[target])
		})
	}
}

func TestRegistrationRejectsInvalidDefinitions(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		mutate       func(*definition)
	}{
		{"foreign_category", "namespace", func(d *definition) { d.Categories[0].ID = "com.example.crafty.review" }},
		{"foreign_route", "namespace", func(d *definition) { d.Routes[1].ID = "org.other.change" }},
		{"foreign_action", "namespace", func(d *definition) { d.Routes[0].Actions[0] = "open" }},
		{"duplicate_category", "duplicate_id", func(d *definition) { d.Categories = append(d.Categories, d.Categories[0]) }},
		{"duplicate_route", "duplicate_id", func(d *definition) { d.Routes[1].ID = d.Routes[0].ID }},
		{"duplicate_action", "duplicate_id", func(d *definition) { d.Routes[1].Actions = d.Routes[0].Actions }},
		{"category_cycle", "category_cycle", func(d *definition) { d.Categories[0].Extends = d.Categories[0].ID }},
		{"unused_cycle", "category_cycle", func(d *definition) {
			d.Categories = append(d.Categories,
				category{"com.example.craft.a", "com.example.craft.b", "A"},
				category{"com.example.craft.b", "com.example.craft.a", "B"})
		}},
		{"unknown_parent", "unknown_parent", func(d *definition) { d.Categories[0].Extends = "org.other.parent" }},
		{"unknown_category", "unknown_category", func(d *definition) { d.Routes[0].Category = "unpublished" }},
		{"wrong_type_same_id", "unavailable_target", func(d *definition) { d.Routes[0].Target.Type = "knowledge" }},
		{"unselected_branch", "unavailable_target", func(d *definition) {
			d.Routes[1].Resolver.Choices["other"] = Target{"skill", "org.other.unbound"}
		}},
		{"write_below_read_only", "read_only", func(d *definition) { d.Categories[0].Extends = "fact_query" }},
		{"external_below_read_only", "read_only", func(d *definition) {
			d.Routes[0].Policy = Policy{"external", "critical", true, true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := craft(t).doc
			tc.mutate(&doc)
			p, err := DecodePackageJSON(encode(t, doc))
			require.NoError(t, err, "反例必须先通过结构校验")
			s, err := p.Preflight(catalog())
			require.ErrorContains(t, err, "routing."+tc.reason)
			require.Nil(t, s)
		})
	}
}

func TestRegistrationChecksTrustedCatalog(t *testing.T) {
	p := craft(t)
	for _, tc := range []struct {
		name, reason string
		mutate       func(*Catalog)
	}{
		{"owner", "namespace", func(c *Catalog) { c.Namespace = "com.other" }},
		{"incomplete_parent", "unknown_policy", func(c *Catalog) { c.Categories["collaboration_request"] = CategoryRule{} }},
		{"contradictory_parent", "read_only", func(c *Catalog) {
			c.Categories["collaboration_request"] = CategoryRule{Minimum: write, ReadOnly: true}
		}},
		{"existing_action", "action_conflict", func(c *Catalog) {
			c.Actions = map[string]string{"com.example.craft.progress.open": "other.route"}
		}},
		{"missing_target_version", "unavailable_target", func(c *Catalog) { c.Targets[query] = Binding{Policy: read} }},
		{"unknown_metadata", "unknown_policy", func(c *Catalog) { c.Targets[query] = Binding{Version: "v1"} }},
		{"missing_resolver", "invalid_resolver", func(c *Catalog) { delete(c.Targets, resolve) }},
		{"unapproved_resolver", "invalid_resolver", func(c *Catalog) { c.Targets[resolve] = Binding{Version: "v1", Policy: read} }},
		{"mutating_resolver", "invalid_resolver", func(c *Catalog) {
			c.Targets[resolve] = Binding{Version: "v3", CanResolve: true, Policy: write}
		}},
		{"unknown_risk", "unknown_policy", func(c *Catalog) {
			c.Targets[resolve] = Binding{Version: "v3", CanResolve: true, Policy: Policy{Effect: "read"}}
		}},
		{"write_dependency", "read_only", func(c *Catalog) { c.Targets[query] = Binding{Version: "v1", Policy: write} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := catalog()
			tc.mutate(&c)
			s, err := p.Preflight(c)
			require.ErrorContains(t, err, "routing."+tc.reason)
			require.Nil(t, s)
		})
	}
}

func TestMergePolicies(t *testing.T) {
	_, err := MergePolicies()
	require.ErrorContains(t, err, "missing_policy")
	_, err = MergePolicies(none, Policy{Risk: "high"})
	require.ErrorContains(t, err, "unknown_policy")
	merged, err := MergePolicies(none, high, read, write, Policy{"external", "low", false, false}, Policy{"read", "critical", false, false})
	require.NoError(t, err)
	require.Equal(t, Policy{"external", "critical", true, true}, merged)
}

func TestResolverCannotDispatchOrRequestApprovals(t *testing.T) {
	for _, target := range []Target{query, review, change} {
		c := catalog()
		c.Targets[target] = c.Targets[resolve]
		_, err := craft(t).Preflight(c)
		require.ErrorContains(t, err, "routing.unavailable_target")
	}
	for _, flags := range []Policy{{Effect: "read", Risk: "low", Approval: true}, {Effect: "read", Risk: "low", Confirmation: true}} {
		c := catalog()
		c.Targets[resolve] = Binding{Version: "v3", CanResolve: true, Policy: flags}
		_, err := craft(t).Preflight(c)
		require.ErrorContains(t, err, "routing.invalid_resolver")
	}
}
