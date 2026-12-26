package routing

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

const craftYAML = `api_version: powerx.routing/v1
namespace: com.example.craft
revision: 7
categories:
  - id: com.example.craft.sample_review
    extends: collaboration_request
    name: 打样变更申请
routes:
  - id: com.example.craft.progress
    category: fact_query
    description: 查询当前客户的打样进度
    actions: [com.example.craft.progress.open]
    examples: [我的样品做到哪一步了]
    target: {type: skill, id: com.example.craft.sample-query}
    policy: {effect: read, risk: low, confirmation: false, approval: false}
  - id: com.example.craft.change
    category: com.example.craft.sample_review
    description: 根据打样状态准备变更申请
    examples: [帮我提交打样变更申请]
    resolver:
      capability_id: com.example.craft.change.resolve
      choices:
        standard: {type: skill, id: com.example.craft.change-request}
        review: {type: workflow, id: com.example.craft.review-request}
    policy: {effect: write, risk: medium, confirmation: true, approval: false}
`

const (
	selection = `{
		"contract_version":1, "outcome":"selected", "reason_code":"production_started",
		"route_id":"com.example.craft.change", "revision":7, "category":"com.example.craft.sample_review",
		"target":{"type":"workflow","id":"com.example.craft.review-request"},
		"policy":{"effect":"write","risk":"high","confirmation":true,"approval":true},
		"resolver_result":{"choice":"review","reason_code":"production_started","evidence_ref":"234acf3b-ea31-4cb3-a3ef-100000000001"}
	}`
	clarification = `{"contract_version":1,"outcome":"clarify","reason_code":"routing.ambiguous"}`
)

func encode(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	require.NoError(t, err)
	return b
}

func craft(t *testing.T) *Package {
	t.Helper()
	p, err := DecodePackageYAML([]byte(craftYAML))
	require.NoError(t, err)
	return p
}

func TestOfflineSchemaBundle(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"network", `"$ref": "routing-policy.v1.schema.json"`, `"$ref": "https://other.invalid/policy"`, "external_schema_disabled"},
		{"file", `"$ref": "routing-policy.v1.schema.json"`, `"$ref": "file:///unexpected.json"`, "external_schema_disabled"},
		{"unknown_fragment", "#/$defs/id", "#/$defs/missing", "missing"},
		{"wrong_id", baseID, baseID + "old/", "schema_identity"},
		{"draft", "draft/2020-12", "draft/2019-09", "schema_identity"},
		{"duplicate_key", `"title":`, `"title": "old", "title":`, "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{}
			for _, name := range []string{packageSchema, policySchema, decisionSchema, replySchema} {
				path := "contracts/" + name
				raw, err := contracts.ReadFile(path)
				require.NoError(t, err)
				if name == packageSchema {
					require.Contains(t, string(raw), tc.from)
					raw = bytes.Replace(raw, []byte(tc.from), []byte(tc.to), 1)
				}
				files[path] = &fstest.MapFile{Data: raw}
			}
			_, err := compileSchemas(files)
			require.ErrorContains(t, err, tc.want)
		})
	}
	_, err := compileSchemas(fstest.MapFS{})
	require.Error(t, err)
}

func TestStrictPackageYAML(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"duplicate_root", "revision: 7", "revision: 7\nrevision: 7"},
		{"duplicate_policy", "approval: false", `approval: true, "approval": false`},
		{"duplicate_choice", "review: {", "review: {}\n        review: {"},
		{"numeric_key", "review: {", "42: {"},
		{"tag_value", "revision: 7", "revision: !custom 7"},
		{"tag_key", "revision: 7", "!local revision: 7"},
		{"tag_map", "target: {", "target: !custom {"},
		{"tag_seq", "actions: [", "actions: !extra ["},
		{"merge", "effect: read", "<<: {effect: read}"},
		{"anchor", "revision: 7", "revision: &ref 7"},
		{"alias", "revision: 7", "revision: *missing"},
		{"document", "revision: 7", "revision: 7\n---"},
		{"quoted_bool", "confirmation: false", `confirmation: "false"`},
		{"old_bool", "confirmation: false", "confirmation: yes"},
		{"missing_bool", ", approval: false", ""},
		{"null_bool", "approval: false", "approval: null"},
		{"bad_revision", "revision: 7", "revision: 7.2"},
		{"leading_zero", "revision: 7", "revision: 010"},
		{"hex_revision", "revision: 7", "revision: 0x7"},
		{"revision_overflow", "revision: 7", "revision: 9223372036854775808"},
		{"custom_version", "routing/v1", "routing/v2"},
		{"no_route", "routes:", "invalid:"},
		{"empty", craftYAML, ""},
		{"trailing", craftYAML, craftYAML + "---\n{}"},
		{"invalid_utf8", "revision: 7", "revision: \xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Contains(t, craftYAML, tc.from)
			raw := strings.Replace(craftYAML, tc.from, tc.to, 1)
			p, err := DecodePackageYAML([]byte(raw))
			require.Error(t, err)
			require.Nil(t, p)
		})
	}
}

func TestStrictPackageJSON(t *testing.T) {
	base := string(encode(t, craft(t).doc))
	for _, tc := range []struct{ name, from, to string }{
		{"duplicate_escaped_key", `"revision":7`, `"revision":8,"\u0072evision":7`},
		{"duplicate_nested", `"approval":false`, `"approval":true,"approval":false`},
		{"case_alias", `"approval":false`, `"Approval":true,"approval":false`},
		{"trailing", base, base + " null"},
		{"invalid_utf8", "打样", "\xff"},
		{"bool_string", `"approval":false`, `"approval":"false"`},
		{"unknown_field", `"type":"skill"`, `"type":"skill","url":"https://example.invalid"`},
		{"spoof_actor", `"revision":7`, `"revision":7,"tenant_uuid":"bad"`},
		{"no_key", `"revision":7,`, ""},
		{"revision_zero", `"revision":7`, `"revision":0`},
		{"revision_overflow", `"revision":7`, `"revision":9223372036854775808`},
		{"wrong_version", "routing/v1", "routing/v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Contains(t, base, tc.from)
			p, err := DecodePackageJSON([]byte(strings.Replace(base, tc.from, tc.to, 1)))
			require.Error(t, err)
			require.Nil(t, p)
		})
	}
}

func TestRouteShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*route)
	}{
		{"two_targets", func(r *route) { r.Resolver = craft(t).doc.Routes[1].Resolver }},
		{"no_target", func(r *route) { r.Target = nil }},
		{"no_entry", func(r *route) { r.Actions, r.Examples = nil, nil }},
		{"repeated_actions", func(r *route) { r.Actions = append(r.Actions, r.Actions[0]) }},
		{"repeated_examples", func(r *route) { r.Examples = append(r.Examples, r.Examples[0]) }},
		{"url", func(r *route) { r.Target.ID = "https://example.invalid" }},
		{"script", func(r *route) { r.Target.Type = "script" }},
		{"unknown_protocol", func(r *route) { r.Target.Type = "mcp" }},
		{"empty_description", func(r *route) { r.Description = "   " }},
		{"long_id", func(r *route) { r.Target.ID = strings.Repeat("a", 161) }},
		{"bad_id", func(r *route) { r.ID = "com.example.craft..x" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := craft(t).doc
			tc.mutate(&doc.Routes[0])
			_, err := DecodePackageJSON(encode(t, doc))
			require.ErrorContains(t, err, "routing.schema")
		})
	}
}

func TestPolicyAndResultSchema(t *testing.T) {
	policy := `{"effect":"read","risk":"low","confirmation":false,"approval":false}`
	p, err := DecodePolicy([]byte(policy))
	require.NoError(t, err)
	require.Equal(t, Policy{Effect: "read", Risk: "low"}, p)
	for _, raw := range []string{
		strings.Replace(policy, `,"confirmation":false`, "", 1),
		strings.Replace(policy, `,"approval":false`, "", 1),
		strings.Replace(policy, "read", "unknown", 1),
		strings.Replace(policy, "low", "unknown", 1),
		strings.Replace(policy, "false", "0", 1),
		strings.Replace(policy, "false", "null", 1),
		policy + policy,
	} {
		_, err := DecodePolicy([]byte(raw))
		require.Error(t, err, raw)
	}
	d, err := DecodeDecision([]byte(selection))
	require.NoError(t, err)
	wire := string(encode(t, d.ResolverResult))
	res, err := DecodeResolverResult([]byte(wire))
	require.NoError(t, err)
	require.Equal(t, *d.ResolverResult, res)
	padded := wire + strings.Repeat(" ", MaxResolverResultBytes-len(wire))
	_, err = DecodeResolverResult([]byte(padded))
	require.NoError(t, err)
	_, err = DecodeResolverResult([]byte(padded + " "))
	require.ErrorContains(t, err, "routing.result_too_large")
	for _, raw := range []string{
		strings.Replace(wire, "review", "bad/choice", 1),
		strings.Replace(wire, res.EvidenceRef, "not-a-uuid", 1),
		strings.Replace(wire, `"`+res.EvidenceRef+`"`, "42", 1),
		strings.Replace(wire, "{", `{"target":{},`, 1),
		strings.Replace(wire, "{", `{"choice":"other",`, 1),
	} {
		_, err := DecodeResolverResult([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestUnsupportedTransportVersion(t *testing.T) {
	_, err := DecodePackageYAML([]byte(strings.Replace(craftYAML, "powerx.routing/v1", "powerx.routing/v2", 1)))
	require.ErrorIs(t, err, ErrUnsupportedVersion)
	_, err = DecodeDecision([]byte(strings.Replace(clarification, `"contract_version":1`, `"contract_version":2`, 1)))
	require.ErrorIs(t, err, ErrUnsupportedVersion)
}

func TestDecisionSchema(t *testing.T) {
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(selection), &doc))
	for _, name := range []string{"route_id", "category", "revision", "target", "policy"} {
		t.Run("selected_requires_"+name, func(t *testing.T) {
			v := doc[name]
			delete(doc, name)
			_, err := DecodeDecision(encode(t, doc))
			require.Error(t, err)
			doc[name] = v
		})
	}
	for _, outcome := range []string{"clarify", "blocked", "no_match"} {
		t.Run(outcome, func(t *testing.T) {
			var d map[string]any
			require.NoError(t, json.Unmarshal([]byte(clarification), &d))
			d["outcome"] = outcome
			_, err := DecodeDecision(encode(t, d))
			require.NoError(t, err)
			for _, name := range []string{"route_id", "category", "revision", "target", "policy", "resolver_result"} {
				d[name] = doc[name]
				_, err := DecodeDecision(encode(t, d))
				require.Error(t, err, name)
				delete(d, name)
			}
		})
	}
	for _, tc := range []struct{ from, to string }{
		{`"contract_version":1`, `"contract_version":2`},
		{`"approval":true`, `"approval":null`},
		{`,"approval":true`, ""},
		{`"confirmation":true,`, ""},
		{`"234acf3b-ea31-4cb3-a3ef-100000000001"`, "42"},
		{"234acf3b-ea31-4cb3-a3ef-100000000001", "not-uuid"},
		{`"outcome":"selected"`, `"outcome":"blocked"`},
		{`"outcome":"selected"`, `"outcome":"unrecognized"`},
		{`"contract_version":1`, `"contract_version":1,"url":"bad"`},
	} {
		require.Contains(t, selection, tc.from)
		_, err := DecodeDecision([]byte(strings.Replace(selection, tc.from, tc.to, 1)))
		require.Error(t, err)
	}
}

func TestBusinessReplyContract(t *testing.T) {
	valid := `{"schema":"powerx.business-reply/v1","source_digest":"sha256:` + strings.Repeat("a", 64) +
		`","outcome":"unknown","items":[{"goal":"goal_01","kind":"unknown","next":"checkReceipt"}]}`
	view, err := DecodeBusinessReply([]byte(valid))
	require.NoError(t, err)
	require.Equal(t, "checkReceipt", view.Items[0].Next)
	for _, pair := range [][2]string{
		{"goal_01", "goal_02"}, {"goal_01", "goal_33"}, {"checkReceipt", "retry"}, {"unknown", "blocked"},
		{"checkReceipt", "none"}, {"sha256:", "missing:"}, {`"kind":`, `"text":"raw","kind":`},
		{`"schema":`, `"schema":"other","schema":`}, {`"goal":`, `"Goal":`},
		{`"items":`, `"capability_id":"other","items":`},
	} {
		_, err := DecodeBusinessReply([]byte(strings.Replace(valid, pair[0], pair[1], 1)))
		require.Error(t, err, pair)
	}
	_, err = DecodeBusinessReply([]byte(strings.Replace(valid, "/v1", "/v2", 1)))
	require.ErrorIs(t, err, ErrUnsupportedVersion)
}
