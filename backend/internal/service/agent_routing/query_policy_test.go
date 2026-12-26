package agent_routing

import (
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/stretchr/testify/require"
)

func TestT009SameInstallationAndVersion(t *testing.T) {
	for _, id := range []string{spu.Skill, spu.ListSkill} {
		p, ok := spu.ForSkill(id, spu.ListVersion)
		require.True(t, ok)
		for _, change := range []string{"valid", "executable", "installation", "skill", "version", "prepare", "inspect", "target"} {
			res := Resource{Installation: "installed", SkillPin: "pin", ImplementationSHA256: spu.ListImage}
			res.Target.ID = p.Read
			res.Binding.Version = p.Version
			res.Preparer = &ReadBinding{ID: p.Prepare, Installation: res.Installation, Version: p.Version, SkillPin: res.SkillPin}
			res.Inspector = ReadBinding{ID: p.Inspect, Installation: res.Installation, Version: p.Version, SkillPin: res.SkillPin}
			switch change {
			case "executable":
				res.ImplementationSHA256 = ""
			case "installation":
				res.Inspector.Installation = "old"
			case "skill":
				res.SkillPin = "other"
			case "version":
				res.Binding.Version = "0.4.17"
			case "prepare":
				res.Preparer.Version = "0.4.15"
			case "inspect":
				res.Inspector.ID = p.Read
			case "target":
				res.Target.ID = p.Prepare
			}
			_, _, err := queryPolicy(res)
			if change == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err, change)
			}
		}
	}
}

func TestT009TwoDecisionsOneInput(t *testing.T) {
	for _, tc := range []struct {
		target, text string
		input        map[string]any
		action       string
	}{
		{spu.ListRead, "目前我们最新的有多少个商品，给我前十个就行", nil, ""},
		{spu.ListRead, "最近有更新的是哪两件商品", map[string]any{"limit": float64(10)}, ""},
		{spu.ListRead, "只要总数，不用列出前十件商品", nil, ""},
		{spu.ListRead, "按销量列出十件商品", nil, ""},
		{spu.ListRead, "只看草稿商品", nil, ""},
		{spu.ListRead, "第2页商品", nil, ""},
		{spu.ListRead, "前十一件", nil, ""},
		{spu.ListRead, "前 3 件和前十件", nil, ""},
		{spu.ListRead, "", map[string]any{"limit": float64(1)}, spu.ListAction},
		{spu.ListRead, "", map[string]any{"limit": float64(1), "user_all": true}, spu.ListAction},
		{spu.Read, "查 PX-11", map[string]any{"spu_code": "PX-11"}, ""},
		{spu.Read, "查 PX-110", map[string]any{"spu_code": "PX-11"}, ""},
		{spu.Read, "查一个商品状态", nil, ""},
		{spu.Read, "", map[string]any{"spu_code": "PX-11"}, spu.Action},
	} {
		profile, ok := spu.ForOperation(tc.target, spu.ListVersion)
		require.True(t, ok)
		p, _, err := profile.Query()
		require.NoError(t, err)
		g := goal{Action: tc.action, Inputs: tc.input}
		old := legacyQuery(tc.target, &g, tc.text)
		next := declaredQuery(p, &g, tc.text)
		require.Equal(t, old, next, tc.text)
		_, outcome := compareQuery(old, next)
		require.Equal(t, "equal", outcome)
		require.Equal(t, tc.input, g.Inputs)
	}
}
func TestT009RejectWideningAndUnreviewedChange(t *testing.T) {
	profile, _ := spu.ForSkill(spu.ListSkill, spu.ListVersion)
	p, _, err := profile.Query()
	require.NoError(t, err)
	g := goal{}
	for _, text := range []string{"按评分排序的商品", "列出最近 3 天更新的商品", "按商品名称排序", "列出昨天的商品"} {
		result, mode := compareQuery(legacyQuery(p.Target, &g, text), declaredQuery(p, &g, text))
		require.Equal(t, "narrowed", mode, text)
		require.Equal(t, "spu_list_unsupported", result.Reason)
	}
	window := "列出最近 30 天更新的商品"
	rejected, mode := compareQuery(legacyQuery(p.Target, &g, window), declaredQuery(p, &g, window))
	require.Equal(t, "different_rejection", mode)
	require.Equal(t, "spu_list_unsupported", rejected.Reason)
	for _, old := range []queryDecision{
		{Reason: "spu_list_unsupported"}, {CountOnly: true}, {Inputs: map[string]any{"limit": float64(1)}}, {Missing: []string{"spu_code"}},
	} {
		result, mode := compareQuery(old, queryDecision{})
		require.Equal(t, "mismatch", mode)
		require.Equal(t, "unavailable", result.Reason)
	}
}
