package routing

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func reviewGoal() Goal {
	now := time.Unix(1800000000, 0)
	scope := EvidenceScope{TenantUUID: uuid.New(), InvocationUUID: uuid.New(), ObjectUUID: uuid.New(), ObjectVersion: "3"}
	return Goal{
		RouteID: "com.example.craft.change", TargetVersion: "v2", Minimum: none, Scope: scope, Now: now,
		Evidence: &Evidence{
			Scope: scope, CapabilityID: resolve.ID, Version: "v3", ExpiresAt: now.Add(time.Minute),
			Result: ResolverResult{"review", "production_started", "234acf3b-ea31-4cb3-a3ef-100000000001"},
		},
	}
}

func TestTrustedSelection(t *testing.T) {
	s, err := craft(t).Preflight(catalog())
	require.NoError(t, err)
	d, err := s.CheckDecision([]byte(selection), reviewGoal())
	require.NoError(t, err)
	require.Equal(t, review, *d.Target)
	require.Equal(t, Policy{"write", "high", true, true}, *d.Policy)

	// 另一个受信选择走不同目标，审批约束按所选目标计算。
	g := reviewGoal()
	g.Evidence.Result.Choice = "standard"
	g.TargetVersion = "v1"
	d.ResolverResult.Choice = "standard"
	*d.Target, *d.Policy = change, write
	_, err = s.CheckDecision(encode(t, d), g)
	require.NoError(t, err)
}

func TestRejectForgedSelection(t *testing.T) {
	s, err := craft(t).Preflight(catalog())
	require.NoError(t, err)
	for _, tc := range []struct {
		name, reason string
		mutate       func(*Decision, *Goal)
	}{
		{"unknown_route", "snapshot_mismatch", func(d *Decision, g *Goal) { g.RouteID = "unknown" }},
		{"different_goal", "snapshot_mismatch", func(d *Decision, g *Goal) { d.RouteID = "com.example.craft.progress" }},
		{"revision", "snapshot_mismatch", func(d *Decision, g *Goal) { d.Revision++ }},
		{"category", "snapshot_mismatch", func(d *Decision, g *Goal) { d.Category = "fact_query" }},
		{"target_version", "target_version", func(d *Decision, g *Goal) { g.TargetVersion = "v9" }},
		{"unknown_action", "unknown_action", func(d *Decision, g *Goal) { g.Action = "com.example.craft.progress.open" }},
		{"missing", "missing_result", func(d *Decision, g *Goal) { d.ResolverResult = nil }},
		{"undeclared", "choice_mismatch", func(d *Decision, g *Goal) { d.ResolverResult.Choice = "pay" }},
		{"swapped_target", "choice_mismatch", func(d *Decision, g *Goal) { *d.Target = change }},
		{"resolver_timeout", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence = nil }},
		{"wrong_tenant", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence.Scope.TenantUUID = uuid.New() }},
		{"wrong_call", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence.Scope.InvocationUUID = uuid.New() }},
		{"wrong_object", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence.Scope.ObjectUUID = uuid.New() }},
		{"changed_object", "invalid_evidence", func(d *Decision, g *Goal) { g.Scope.ObjectVersion = "4" }},
		{"missing_object_version", "invalid_evidence", func(d *Decision, g *Goal) {
			g.Scope.ObjectVersion = ""
			g.Evidence.Scope = g.Scope
		}},
		{"blank_object_version", "invalid_evidence", func(d *Decision, g *Goal) {
			g.Scope.ObjectVersion = " "
			g.Evidence.Scope = g.Scope
		}},
		{"nil_call", "invalid_evidence", func(d *Decision, g *Goal) {
			g.Scope.InvocationUUID = uuid.Nil
			g.Evidence.Scope = g.Scope
		}},
		{"wrong_capability", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence.CapabilityID = "other.resolve" }},
		{"wrong_resolver_version", "invalid_evidence", func(d *Decision, g *Goal) { g.Evidence.Version = "old" }},
		{"wrong_ref", "invalid_evidence", func(d *Decision, g *Goal) { d.ResolverResult.EvidenceRef = uuid.NewString() }},
		{"nil_ref", "invalid_evidence", func(d *Decision, g *Goal) {
			d.ResolverResult.EvidenceRef = uuid.Nil.String()
			g.Evidence.Result = *d.ResolverResult
		}},
		{"mismatched_reason", "invalid_evidence", func(d *Decision, g *Goal) { d.ResolverResult.ReasonCode = "other" }},
		{"expired", "invalid_evidence", func(d *Decision, g *Goal) { g.Now = g.Evidence.ExpiresAt }},
		{"downgrade_effect", "policy_mismatch", func(d *Decision, g *Goal) { d.Policy.Effect = "read" }},
		{"drop_confirmation", "policy_mismatch", func(d *Decision, g *Goal) { d.Policy.Confirmation = false }},
		{"drop_approval", "policy_mismatch", func(d *Decision, g *Goal) { d.Policy.Approval = false }},
		{"stricter_tenant", "policy_mismatch", func(d *Decision, g *Goal) { g.Minimum.Risk = "critical" }},
		{"missing_metadata", "unknown_policy", func(d *Decision, g *Goal) { g.Minimum = Policy{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := DecodeDecision([]byte(selection))
			require.NoError(t, err)
			g := reviewGoal()
			tc.mutate(d, &g)
			wire := encode(t, d)
			_, err = DecodeDecision(wire)
			require.NoError(t, err, "语义反例须通过 Schema")
			got, err := s.CheckDecision(wire, g)
			require.ErrorContains(t, err, "routing."+tc.reason)
			require.Nil(t, got)
		})
	}
}

func TestStaticEntryPoints(t *testing.T) {
	doc := craft(t).doc
	r := doc.Routes[0]
	d := Decision{ContractVersion: 1, Outcome: "selected", ReasonCode: "exact", RouteID: r.ID,
		Revision: 7, Category: r.Category, Target: r.Target, Policy: &r.Policy}
	g := Goal{RouteID: r.ID, TargetVersion: "v1", Minimum: none}
	s, err := craft(t).Preflight(catalog())
	require.NoError(t, err)
	for _, action := range []string{"", r.Actions[0]} {
		g.Action = action
		got, err := s.CheckDecision(encode(t, d), g)
		require.NoError(t, err)
		require.Equal(t, query, *got.Target)
	}
	g.Minimum = write
	_, err = s.CheckDecision(encode(t, d), g)
	require.ErrorContains(t, err, "read_only")
	g.Minimum = none
	d.ResolverResult = &reviewGoal().Evidence.Result
	_, err = s.CheckDecision(encode(t, d), g)
	require.ErrorContains(t, err, "static_mismatch")
	d.ResolverResult = nil

	doc.Routes[0].Examples = nil
	actionOnly, err := DecodePackageJSON(encode(t, doc))
	require.NoError(t, err)
	s, err = actionOnly.Preflight(catalog())
	require.NoError(t, err)
	_, err = s.CheckDecision(encode(t, d), g)
	require.NoError(t, err)
	g.Action = ""
	_, err = s.CheckDecision(encode(t, d), g)
	require.ErrorContains(t, err, "action_only")
}

func TestNonExecutingDecisions(t *testing.T) {
	s, err := craft(t).Preflight(catalog())
	require.NoError(t, err)
	d, err := s.CheckDecision([]byte(clarification), Goal{})
	require.NoError(t, err)
	require.Nil(t, d.Target)
	d.Outcome = "no_match"
	_, err = s.CheckDecision(encode(t, d), Goal{})
	require.NoError(t, err)
	_, err = s.CheckDecision(encode(t, d), Goal{RouteID: "com.example.craft.progress", Action: "com.example.craft.progress.open"})
	require.ErrorContains(t, err, "invalid_no_match")
	unknown := Goal{Action: "org.unavailable.action"}
	_, err = s.CheckDecision(encode(t, d), unknown)
	require.ErrorContains(t, err, "unknown_action")
	d.Outcome = "blocked"
	_, err = s.CheckDecision(encode(t, d), unknown)
	require.NoError(t, err)
	_, err = (*Snapshot)(nil).CheckDecision([]byte(selection), reviewGoal())
	require.ErrorContains(t, err, "missing_snapshot")
	_, err = s.CheckDecision([]byte("{}"), reviewGoal())
	require.Error(t, err)
}

func TestConcurrentChecksUseFrozenDependencies(t *testing.T) {
	c := catalog()
	s, err := craft(t).Preflight(c)
	require.NoError(t, err)
	delete(c.Targets, review)
	for i := 0; i < 8; i++ {
		t.Run("shared", func(t *testing.T) {
			t.Parallel()
			_, err := s.CheckDecision([]byte(selection), reviewGoal())
			require.NoError(t, err)
			_, err = craft(t).Preflight(c)
			require.ErrorContains(t, err, "unavailable_target")
		})
	}
}
