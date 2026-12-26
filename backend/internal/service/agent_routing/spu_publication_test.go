package agent_routing

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/stretchr/testify/require"
)

func TestSPUListMergePreservesIndependentRoutesAndRejectsConflicts(t *testing.T) {
	read := func(skill string) []byte {
		p, ok := spu.ForSkill(skill, spu.ListVersion)
		require.True(t, ok)
		raw, err := os.ReadFile("spustatus/testdata/" + p.Version + "/" + p.RoutingPath())
		require.NoError(t, err)
		return raw
	}
	status, listing := read(spu.Skill), read(spu.ListSkill)
	var doc spuDocument
	require.NoError(t, json.Unmarshal(status, &doc))
	other := json.RawMessage(strings.ReplaceAll(string(doc.Routes[0]), ".spu.status.", ".order.status."))
	doc.Revision = 19
	doc.Routes = append(doc.Routes, other)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	merged, same, err := mergeSPU(raw, status, listing, false)
	require.NoError(t, err)
	require.False(t, same)
	pkg, err := r.DecodePackageJSON(merged)
	require.NoError(t, err)
	require.EqualValues(t, 20, pkg.Revision())
	require.Len(t, pkg.Definitions(), 3)
	require.Equal(t, spu.Route, pkg.Definitions()[0].ID)
	require.Equal(t, spu.Plugin+".product.order.status.lookup", pkg.Definitions()[1].ID)
	require.Equal(t, spu.ListRoute, pkg.Definitions()[2].ID)
	var result spuDocument
	require.NoError(t, json.Unmarshal(merged, &result))
	require.JSONEq(t, string(other), string(result.Routes[1]))
	again, same, err := mergeSPU(merged, status, listing, true)
	require.NoError(t, err)
	require.True(t, same)
	require.Equal(t, merged, again)
	for _, conflict := range []string{
		strings.ReplaceAll(string(merged), spu.Route, spu.Route+".different"),
		strings.ReplaceAll(string(merged), spu.Action, spu.Action+".different"),
		strings.ReplaceAll(string(merged), spu.ListRead, spu.Read),
		strings.ReplaceAll(string(merged), spu.ListRoute, spu.Route),
	} {
		_, _, err := mergeSPU([]byte(conflict), status, listing, true)
		require.ErrorIs(t, err, ErrConflict)
	}
	_, _, err = mergeSPU(raw, status, status, true)
	require.ErrorIs(t, err, ErrDependency)
}
