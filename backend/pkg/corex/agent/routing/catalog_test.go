package routing

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefinitionViewDoesNotMutatePreflightOrSelection(t *testing.T) {
	pkg := craft(t)
	s, err := pkg.Preflight(catalog())
	require.NoError(t, err)
	view := pkg.Definitions()
	require.Equal(t, "com.example.craft", pkg.Namespace())
	require.ElementsMatch(t, []Target{query, change, review, resolve}, pkg.Dependencies())
	goal := Goal{RouteID: view[0].ID, Action: view[0].Actions[0], TargetVersion: "v1", Minimum: none}
	view[0].Actions[0] = "unexpected"
	view[1].Choices["review"] = query
	static, err := s.Select(goal, nil)
	require.NoError(t, err)
	require.Equal(t, query, *static.Target)
	g := reviewGoal()
	dynamic, err := s.Select(g, &g.Evidence.Result)
	require.NoError(t, err)
	require.Equal(t, review, *dynamic.Target)
	_, err = s.Select(g, nil)
	require.Error(t, err)
	_, err = s.Select(g, &ResolverResult{Choice: "other"})
	require.Error(t, err)
	g.Minimum = Policy{}
	_, err = s.Select(g, &g.Evidence.Result)
	require.Error(t, err)
	_, err = s.Select(Goal{RouteID: "unknown"}, nil)
	require.Error(t, err)
	_, err = (*Snapshot)(nil).Select(Goal{}, nil)
	require.Error(t, err)
}
