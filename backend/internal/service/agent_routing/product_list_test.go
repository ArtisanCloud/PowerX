package agent_routing

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSPUListRequest(t *testing.T) {
	for _, tc := range []struct {
		query string
		limit int
		count bool
	}{
		{"目前我们最新的有多少个商品，给我前十个就行", 10, false},
		{"商品一共有多少件，列出最近更新的十件", 10, false},
		{"列出最近更新的 3 个商品", 3, false},
		{"最近有更新的是哪两件商品", 2, false},
		{"给我前一件商品", 1, false},
		{"商品列表", 10, false},
		{"目前我们有多少个商品？", 1, true},
		{"帮我看看商品有几件", 1, true},
		{"显示最新商品的总数", 1, true},
		{"查一下商品列表一共有多少件", 1, true},
		{"仅统计商品总数，不需要列出明细", 1, true},
		{"只要总数，不用列出前十件商品", 1, true},
		{"Show me the total product count", 1, true},
		{"How many products? Show me the first 3.", 3, false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var g goal
			require.Empty(t, listInputs(&g, tc.query))
			require.Equal(t, map[string]any{"limit": float64(tc.limit)}, g.Inputs)
			require.Equal(t, tc.count, g.CountOnly)
		})
	}
	for _, q := range []string{"前0个商品", "最近11件商品", "前十一件", "列出商品前 1.5 件", "前 3 件和前十件", "前-1件"} {
		g := goal{Inputs: map[string]any{"limit": float64(10)}}
		require.Equal(t, "spu_list_limit", listInputs(&g, q), q)
	}
	for _, q := range []string{"按销量列出十件商品", "新上架的商品", "最早更新的十件商品", "只列草稿商品", "按创建时间排序", "第2页商品"} {
		require.Equal(t, "spu_list_unsupported", listInputs(&goal{}, q), q)
	}
	for _, in := range []map[string]any{
		{"limit": "2"}, {"limit": 0.5}, {"limit": 11.0}, {"limit": 1.0, "user_all": true},
	} {
		require.Equal(t, "spu_list_limit", listInputs(&goal{Inputs: in}, "商品列表"))
	}
}
