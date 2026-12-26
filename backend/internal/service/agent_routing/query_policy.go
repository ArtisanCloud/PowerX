package agent_routing

import (
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	sc "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements/skillcontract"
)

// Both evaluations are pure. They receive the same proposed values, never
// separate credentials, resolver handles or execution budgets.
type queryDecision struct {
	Inputs    map[string]any
	CountOnly bool
	Missing   []string
	Reason    string
}

func legacyQuery(target string, g *goal, text string) queryDecision {
	result := queryDecision{Inputs: g.Inputs}
	if target == spu.ListRead {
		copy := goal{Inputs: g.Inputs, Action: g.Action}
		result.Reason = listInputs(&copy, text)
		result.Inputs, result.CountOnly = copy.Inputs, copy.CountOnly
		return result
	}
	code, provided := g.Inputs["spu_code"]
	input, ok := code.(string)
	if !provided || (ok && (!spu.ValidCode(input) || g.Action == "" && !spu.Mentioned(text, input))) {
		result.Inputs = map[string]any{}
		result.Missing = []string{"spu_code"}
		result.Reason = "spu_code_required"
	}
	return result
}

// Only literal exclusions come from the plugin. Page syntax, explicit
// quantities and count-only phrasing are parsed by Core.
var pageOrRanking = regexp.MustCompile(`第.+页|page\s*\d|best.?selling`)
var datedWindow = regexp.MustCompile(`(?:近|过去|最近)\s*[0-9一二两三四五六七八九十百]+\s*(?:天|周|个月|小时)`)

func outsideList(p sc.QueryPolicy, text string) bool {
	lower := strings.ToLower(text)
	if pageOrRanking.MatchString(lower) || datedWindow.MatchString(lower) {
		return true
	}
	for _, term := range p.Unsupported {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

func declaredQuery(p sc.QueryPolicy, g *goal, text string) queryDecision {
	result := queryDecision{Inputs: g.Inputs}
	if p.Mode == "exact" {
		raw, provided := g.Inputs[p.Input]
		code, ok := raw.(string)
		if !provided || ok && (utf8.RuneCountInString(code) > p.MaximumLength || !spu.ValidCode(code) || g.Action == "" && !spu.Mentioned(text, code)) {
			result.Inputs = map[string]any{}
			result.Missing = []string{p.Input}
			result.Reason = "spu_code_required"
		}
		return result
	}
	limit := p.Default
	if len(g.Inputs) > 0 {
		n, ok := g.Inputs[p.Input].(float64)
		if !ok || len(g.Inputs) != 1 || !(n >= 1 && n <= float64(p.Maximum)) || float64(int(n)) != n {
			result.Reason = "spu_list_limit"
			return result
		}
		limit = int(n)
	}
	if g.Action == "" {
		if outsideList(p, text) {
			result.Reason = "spu_list_unsupported"
			return result
		}
		lower := strings.ToLower(text)
		explicit := false
		for _, expression := range []*regexp.Regexp{listAmount, listUnits} {
			for _, m := range expression.FindAllStringSubmatch(lower, -1) {
				n, ok := listSize(m[1])
				if !ok || n > p.Maximum || explicit && n != limit {
					result.Reason = "spu_list_limit"
					return result
				}
				limit, explicit = n, true
			}
		}
		result.CountOnly = p.CountOnly && (listOnlyCount.MatchString(lower) || !explicit && listCount.MatchString(lower) && !listDetails.MatchString(lower))
		if result.CountOnly {
			limit = 1
		}
	}
	result.Inputs = map[string]any{p.Input: float64(limit)}
	return result
}

func queryPolicy(res Resource) (sc.QueryPolicy, string, error) {
	profile, ok := spu.ForOperation(res.Target.ID, res.Binding.Version)
	if !ok || profile.Read != res.Target.ID || res.SkillPin == "" || res.ImplementationSHA256 != spu.ListImage || res.Installation == "" ||
		res.Preparer == nil || res.Preparer.ID != profile.Prepare || res.Preparer.Version != profile.Version ||
		res.Inspector.ID != profile.Inspect || res.Inspector.Version != profile.Version ||
		res.Preparer.Installation != res.Installation || res.Inspector.Installation != res.Installation ||
		res.Preparer.SkillPin != res.SkillPin || res.Inspector.SkillPin != res.SkillPin {
		return sc.QueryPolicy{}, "", ErrDenied
	}
	return profile.Query()
}

func compareQuery(old, next queryDecision) (queryDecision, string) {
	if reflect.DeepEqual(old, next) {
		return next, "equal"
	}
	if next.Reason == "spu_list_unsupported" {
		switch old.Reason {
		case "":
			return next, "narrowed"
		case "spu_list_limit":
			// The legacy quantity parser reads "最近 30 天" as 30 items.
			// Both paths refused, but this is a window, not a page size.
			return next, "different_rejection"
		}
	}
	return queryDecision{Reason: "unavailable"}, "mismatch"
}

func checkQuery(opt option, g *goal, text string) string {
	res, err := opt.target("")
	if err != nil || res.Target.ID != opt.def.Target.ID {
		return "unavailable"
	}
	selected := legacyQuery(res.Target.ID, g, text)
	if res.Binding.Version != spu.Version || res.Target.ID != spu.Read {
		policy, pin, err := queryPolicy(res)
		if err != nil {
			return "unavailable"
		}
		selected, g.QueryComparison = compareQuery(selected, declaredQuery(policy, g, text))
		g.QueryPin = pin
	}
	g.Inputs, g.CountOnly, g.Missing = selected.Inputs, selected.CountOnly, selected.Missing
	return selected.Reason
}
