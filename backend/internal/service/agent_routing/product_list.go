package agent_routing

import (
	"regexp"
	"strconv"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
)

// The selector chooses among live routes. These checks can only narrow its
// request. In particular a request for a count cannot disclose product names.
var (
	listUnsupported = regexp.MustCompile(`最早|最旧|从旧到新|升序|最久|创建|新建|新增|录入|添加|上架|上新|销量|销售额|畅销|热销|最畅销|价格|库存|新款|售出|下架|草稿|已发布|审核中|分类|品牌|第.+页|下一页|oldest|ascending|created|added|listed|sales|best.?selling|price|inventory|stock|page\s*\d`)
	listCount       = regexp.MustCompile(`多少|总数|几(件|款|个|条|种)|数量|总共|统计|合计|how many|total|count`)
	listOnlyCount   = regexp.MustCompile(`只(看|说|报|要|需|想知道|告诉我|给我).{0,6}(数量|总数|多少|几件)|(?:不要|不需要|别|不用|无需).{0,3}(明细|列表|列|展示|显示|商品名|名字|详情)|count only|only (?:the )?(total|count)|do not list|no details`)
	listDetails     = regexp.MustCompile(`列出|列一下|给我列|清单|明细|哪些|都有啥|(?:给我|显示|展示|查看)(?:商品)?列表|\b(list the|list them|show them|show the latest)\b`)
	listAmount      = regexp.MustCompile(`(?:前|最近|最新|更新的?|展示|显示|给我|取|列出|top|first|last|latest|limit)\s*(?:的\s*)?([+-]?[0-9]+(?:\.[0-9]+)?|[零一二两三四五六七八九十百千万]+)`)
	listUnits       = regexp.MustCompile(`([+-]?[0-9]+(?:\.[0-9]+)?|[零一二两三四五六七八九十百千万]+)\s*(?:件|个|款|条|种|products?|items?)`)
)

func listSize(raw string) (int, bool) {
	if n, ok := map[string]int{
		"一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5,
		"六": 6, "七": 7, "八": 8, "九": 9, "十": 10,
	}[raw]; ok {
		return n, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1 && n <= spu.ListMax
}

// Unsupported sorts/filters must not silently become "updated_at DESC".
// Numeric limits in the original request take precedence over omission or
// implicit rounding by the model. Actions already have an exact typed input.
func listInputs(g *goal, text string) string {
	n := spu.ListMax
	if len(g.Inputs) != 0 {
		var ok bool
		if n, ok = spu.Limit(g.Inputs); !ok {
			return "spu_list_limit"
		}
	}
	if g.Action == "" {
		q := strings.ToLower(text)
		if listUnsupported.MatchString(q) {
			return "spu_list_unsupported"
		}
		explicit := 0
		for _, re := range []*regexp.Regexp{listAmount, listUnits} {
			for _, match := range re.FindAllStringSubmatch(q, -1) {
				size, ok := listSize(match[1])
				if !ok || (explicit > 0 && explicit != size) {
					return "spu_list_limit"
				}
				explicit = size
			}
		}
		if explicit > 0 {
			n = explicit
		}
		g.CountOnly = listOnlyCount.MatchString(q) || listCount.MatchString(q) && explicit == 0 && !listDetails.MatchString(q)
		if g.CountOnly {
			n = 1
		}
	}
	g.Inputs = map[string]any{"limit": float64(n)}
	return ""
}
