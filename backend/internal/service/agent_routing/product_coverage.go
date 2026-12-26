package agent_routing

import (
	"regexp"
	"strconv"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
)

// Closed compatibility adapter for the currently pinned list contract. It
// cannot turn a ranking into a query. Only an explicit new sort and limit on
// the very next authenticated revision may schedule a fresh list read.
var (
	visibleSales = regexp.MustCompile(`^按(?:近|过去|最近)\s*[1-9][0-9]{0,3}\s*天销量列出(?:我能查看的|我有权查看的|当前可见的)前\s*([0-9一二两三四五六七八九十]+)\s*(?:件|个|款)商品[。？?]?$`)
	revisedList  = regexp.MustCompile(`^(?:(?:可以|好的)[，, ]*)?改按最近更新时间[，, ]+先给我看\s*([0-9一二两三四五六七八九十]+)\s*(?:件|个|款)[。？?]?$`)
	bareConsent  = regexp.MustCompile(`(?i)^(?:可以|好的?|同意|确认|行|是的?|ok|yes)[。！!]*$`)
)

func hasListPackage(packages []boundPackage) bool {
	for _, b := range packages {
		if _, err := b.resource(r.Target{Type: "capability", ID: spu.ListRead}); err == nil {
			return true
		}
	}
	return false
}

func productRanking(rec *intakeRecord, text string, opts []option) ([]proposal, bool) {
	pattern := visibleSales
	switch rec.Kind {
	case "new":
		if len(rec.Active) != 4 || rec.Target == nil {
			return nil, false
		}
	case "edit":
		if rec.priorRank == nil || rec.Previous == nil || *rec.Previous != rec.priorRank.Intake.Plan || len(rec.Active) != 3 {
			return nil, false
		}
		pattern = revisedList
	default:
		return nil, false
	}
	m := pattern.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return nil, false
	}
	n, ok := listSize(m[1])
	if !ok {
		return nil, false
	}
	for _, opt := range opts {
		if opt.ID != spu.ListRoute || opt.def.Target.ID != spu.ListRead || !resumableRead(opt) {
			continue
		}
		if rec.Kind == "edit" && (opt.binding.pin != rec.priorRank.Pin || opt.activation != rec.priorRank.Activation) {
			return nil, false
		}
		return []proposal{{Routes: []string{opt.ID}, Inputs: map[string]any{"limit": float64(n)}}}, true
	}
	return nil, false
}

func productCoverage(run Run, rec *intakeRecord, target CoverageTarget, inputs map[string]any) q.BindingPlan {
	ids := map[string]uuid.UUID{}
	for _, f := range rec.Active {
		ids[f.Kind] = f.ID
	}
	n, _ := spu.Limit(inputs)
	step := q.StepBinding{Node: target.Goal}
	plan := q.BindingPlan{Snapshot: run.Snapshot}
	add := func(kind, value string, b q.Consumer, deps ...uuid.UUID) {
		name := "products." + kind
		plan.Terms = append(plan.Terms, q.Term{Term: name, Binding: &b})
		plan.Facts = append(plan.Facts, q.Fact{Item: ids[kind], Term: name, Value: value, Unit: b.Unit, DependsOn: deps})
		step.Uses = append(step.Uses, q.Use{Item: ids[kind], Kind: b.Kind, Ref: b.Ref, Version: b.Version, Input: b.Input})
	}
	rule := func(ref, input, accepted string) q.Consumer {
		return q.Consumer{Kind: "rule", Ref: ref, Version: spu.ListVersion, Input: input, Unit: "enum", Values: []string{accepted}}
	}
	add("scope", "visible", rule("catalog.scope", "/audience", "visible"))
	order, after := "updated_desc", ids["scope"]
	if rec.Kind == "new" {
		// This route has no sales window. That alone cannot establish an L5
		// finding about the tenant's other capabilities.
		add("window", "rolling_days", rule("catalog.window", "/window", "none"), after)
		order, after = "sales_desc", ids["window"]
	}
	add("order", order, rule("catalog.order", "/sort", "updated_desc"), after)
	add("limit", strconv.Itoa(n), q.Consumer{Kind: "capability", Ref: target.Target, Version: target.Version, Input: "/limit", Unit: "item", Min: "1", Max: strconv.Itoa(spu.ListMax), Integer: true}, ids["order"])
	plan.Steps = []q.StepBinding{step}
	return plan
}
