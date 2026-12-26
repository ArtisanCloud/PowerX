package routingcontract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// 仓库级校验读取规格原件，避免后端独立构建时采用的内嵌副本和文档示例漂移。
func TestBusinessRoutingPublishedExamples(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	read := func(dir, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, dir, name))
		require.NoError(t, err)
		return data
	}
	const spec = "specs/024-ai-engineering-skills/contracts"
	for _, name := range []string{"business-routing.v1.schema.json", "routing-policy.v1.schema.json", "routing-decision.v1.schema.json", "business-reply.v1.schema.json"} {
		require.Equal(t, read(spec, name), read("backend/pkg/corex/agent/routing/contracts", name), name)
	}

	examples := regexp.MustCompile("(?ms)^```(yaml|json)\\r?\\n(.*?)^```\\r?$").FindAllSubmatch(read(spec, "business-routing-contract.md"), -1)
	require.Len(t, examples, 4)
	// The final code block is an installation preset, not a routing decision.
	require.Equal(t, "json", string(examples[3][1]))
	var preset struct {
		Schema   string            `json:"schema"`
		Bindings []json.RawMessage `json:"bindings"`
	}
	require.NoError(t, json.Unmarshal(examples[3][2], &preset))
	require.Equal(t, "powerx.ecommerce.spu-defaults/v1", preset.Schema)
	require.NotEmpty(t, preset.Bindings)
	require.Equal(t, "yaml", string(examples[0][1]))
	p, err := routing.DecodePackageYAML(examples[0][2])
	require.NoError(t, err)
	readOnly := routing.Policy{Effect: "read", Risk: "low"}
	none := routing.Policy{Effect: "none", Risk: "low"}
	const resolverID = "com.example.craft.change.resolve"
	c := routing.Catalog{
		Namespace: "com.example.craft",
		Categories: map[string]routing.CategoryRule{
			"fact_query":            {Minimum: readOnly, ReadOnly: true},
			"collaboration_request": {Minimum: none},
		},
		Targets: map[routing.Target]routing.Binding{
			{Type: "skill", ID: "com.example.craft.sample-query"}: {Version: "1", Policy: readOnly},
			{Type: "capability", ID: resolverID}:                  {Version: "2", Policy: readOnly, CanResolve: true},
			{Type: "skill", ID: "com.example.craft.change-request"}: {
				Version: "3", Policy: routing.Policy{Effect: "write", Risk: "medium"},
			},
			{Type: "workflow", ID: "com.example.craft.review-request"}: {
				Version: "4", Policy: routing.Policy{Effect: "write", Risk: "high", Approval: true},
			},
		},
	}
	s, err := p.Preflight(c)
	require.NoError(t, err)
	scope := routing.EvidenceScope{TenantUUID: uuid.New(), InvocationUUID: uuid.New(), ObjectUUID: uuid.New(), ObjectVersion: "v1"}
	now := time.Now()
	goal := routing.Goal{
		RouteID: "com.example.craft.change", TargetVersion: "4", Minimum: none, Now: now, Scope: scope,
		Evidence: &routing.Evidence{
			Scope: scope, CapabilityID: resolverID, Version: "2", ExpiresAt: now.Add(time.Minute),
			Result: routing.ResolverResult{
				Choice: "review", ReasonCode: "production_started", EvidenceRef: "234acf3b-ea31-4cb3-a3ef-100000000001",
			},
		},
	}
	d, err := s.CheckDecision(examples[1][2], goal)
	require.NoError(t, err)
	require.Equal(t, "selected", d.Outcome)
	require.True(t, d.Policy.Confirmation && d.Policy.Approval)
	d, err = s.CheckDecision(examples[2][2], routing.Goal{})
	require.NoError(t, err)
	require.Equal(t, "clarify", d.Outcome)
	require.Nil(t, d.Target)
}
