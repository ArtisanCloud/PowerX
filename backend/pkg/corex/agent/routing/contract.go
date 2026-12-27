// Package routing 离线校验业务任务分发 v1 合同。校验通过不授予执行权。
package routing

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"

	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

// Package 只保存通过校验的声明。避免调用方绕过原始字段检查或在计算摘要后修改定义。
type Package struct {
	doc    definition
	digest string
}

type definition struct {
	APIVersion string     `json:"api_version"`
	Namespace  string     `json:"namespace"`
	Revision   int64      `json:"revision"`
	Categories []category `json:"categories,omitempty"`
	Routes     []route    `json:"routes"`
}

type category struct {
	ID      string `json:"id"`
	Extends string `json:"extends"`
	Name    string `json:"name"`
}

type route struct {
	ID          string    `json:"id"`
	Category    string    `json:"category"`
	Description string    `json:"description"`
	Actions     []string  `json:"actions,omitempty"`
	Examples    []string  `json:"examples,omitempty"`
	Target      *Target   `json:"target,omitempty"`
	Resolver    *resolver `json:"resolver,omitempty"`
	Policy      Policy    `json:"policy"`
}

// Target 使用类型和逻辑键联合定位资源。
type Target struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type resolver struct {
	CapabilityID string            `json:"capability_id"`
	Choices      map[string]Target `json:"choices"`
}

// Policy 描述最低要求，两个布尔值均须显式出现在传输对象中。
type Policy struct {
	Effect       string `json:"effect"`
	Risk         string `json:"risk"`
	Confirmation bool   `json:"confirmation"`
	Approval     bool   `json:"approval"`
}

// ResolverResult 仅携带选项、原因和证据引用。
type ResolverResult struct {
	Choice      string `json:"choice"`
	ReasonCode  string `json:"reason_code"`
	EvidenceRef string `json:"evidence_ref"`
}

// Decision 是单个子目标的决定，只有 selected 可以携带目标。
type Decision struct {
	ContractVersion int             `json:"contract_version"`
	Outcome         string          `json:"outcome"`
	ReasonCode      string          `json:"reason_code"`
	RouteID         string          `json:"route_id,omitempty"`
	Revision        int64           `json:"revision,omitempty"`
	Category        string          `json:"category,omitempty"`
	Target          *Target         `json:"target,omitempty"`
	Policy          *Policy         `json:"policy,omitempty"`
	ResolverResult  *ResolverResult `json:"resolver_result,omitempty"`
}

const (
	baseID         = "https://schemas.powerx.example/024/"
	packageSchema  = "business-routing.v1.schema.json"
	policySchema   = "routing-policy.v1.schema.json"
	decisionSchema = "routing-decision.v1.schema.json"
	replySchema    = "business-reply.v1.schema.json"
	resultSchema   = packageSchema + "#/$defs/resolver_result"
	// MaxResolverResultBytes 限制独立判断调用的原始 JSON 返回体。
	MaxResolverResultBytes = 8 << 10
)

// ErrUnsupportedVersion 表示调用方必须按支持的主版本重新生成声明或决定。
var ErrUnsupportedVersion = errors.New("routing.unsupported_version")

//go:embed contracts/*.schema.json
var contracts embed.FS

var schemas = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	return compileSchemas(contracts)
})

func compileSchemas(files fs.FS) (map[string]*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.Draft = jsonschema.Draft2020
	c.AssertFormat = true
	c.LoadURL = func(string) (io.ReadCloser, error) {
		return nil, fmt.Errorf("routing.external_schema_disabled")
	}
	// 先按约定的绝对 $id 注册全部资源，再编译相对引用和片段。
	for _, name := range []string{packageSchema, policySchema, decisionSchema, replySchema} {
		raw, err := fs.ReadFile(files, "contracts/"+name)
		if err != nil {
			return nil, err
		}
		var doc map[string]any
		if err := utils.DecodeStrictJSON(raw, &doc); err != nil {
			return nil, err
		}
		if doc["$id"] != baseID+name || doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			return nil, fmt.Errorf("routing.schema_identity: %s", name)
		}
		if err := c.AddResource(baseID+name, bytes.NewReader(raw)); err != nil {
			return nil, err
		}
	}
	out := make(map[string]*jsonschema.Schema)
	for _, name := range []string{packageSchema, policySchema, decisionSchema, replySchema, resultSchema} {
		schema, err := c.Compile(baseID + name)
		if err != nil {
			return nil, err
		}
		out[name] = schema
	}
	return out, nil
}

// 以原始对象校验字段名和存在性，避免 Go 将缺失的布尔值解释为 false。
func decode(raw []byte, schema string, dst any) (map[string]any, error) {
	compiled, err := schemas()
	if err != nil {
		return nil, err
	}
	if err := utils.DecodeStrictJSON(raw, dst); err != nil {
		return nil, fmt.Errorf("routing.json: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // 大修订号不能经 float64 舍入。
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	if schema == packageSchema && doc["api_version"] != "powerx.routing/v1" ||
		schema == decisionSchema && doc["contract_version"] != json.Number("1") ||
		schema == replySchema && doc["schema"] != BusinessReplySchema {
		return nil, ErrUnsupportedVersion
	}
	if err := compiled[schema].Validate(doc); err != nil {
		return nil, fmt.Errorf("routing.schema: %w", err)
	}
	return doc, nil
}

// BusinessReplySchema identifies the optional Core-authored presentation.
const BusinessReplySchema = "powerx.business-reply/v1"

// BusinessReply is a display-only companion. Arbitrary messages, object
// identities, routing parameters and executable actions are not accepted.
type BusinessReply struct {
	Coverage     []RequirementResult `json:"coverage,omitempty"`
	Schema       string              `json:"schema"`
	SourceDigest string              `json:"source_digest"`
	Outcome      string              `json:"outcome"`
	Items        []BusinessReplyItem `json:"items"`
}

// RequirementResult contains only closed, localized categories in source order.
// No references, customer text, resource names or internal diagnostics.
type RequirementResult struct {
	Role     string `json:"role"`
	Stage    string `json:"stage"`
	Result   string `json:"result"`
	Earlier  bool   `json:"earlier"`
	Optional bool   `json:"optional"`
}

// BusinessReplyItem contains a typed, bounded page only for verified product queries.
type BusinessReplyItem struct {
	Products *Products `json:"products,omitempty"`
	Goal     string    `json:"goal"`
	Kind     string    `json:"kind"`
	Next     string    `json:"next"`
}

// BusinessOutcome summarizes the verified goals for the reply and the planner.
// An uncertain operation must remain visible even if another goal needs input.
func BusinessOutcome(items []BusinessReplyItem) (outcome string, needsInput bool) {
	finished, skipped := 0, 0
	uncertain, approval := false, false
	for _, item := range items {
		switch item.Kind {
		case "result", "empty", "productList":
			finished++
		case "skipped":
			skipped++
		case "unknown", "busy", "duplicate", "productListUnverified", "readUnverified":
			uncertain = true
		case "confirm", "ambiguous", "missingInput", "spuCodeRequired":
			needsInput = true
		case "approval":
			approval = true
		}
	}
	switch {
	case finished > 0 && finished+skipped == len(items):
		return "completed", needsInput
	case finished > 0:
		return "partial", needsInput
	case uncertain:
		return "unknown", needsInput
	case needsInput:
		return "needs_input", true
	case approval:
		return "awaiting_approval", false
	default:
		return "blocked", false
	}
}

// DecodeBusinessReply checks the companion including the one-to-one ordering
// of goals. It grants no authority to resume a task.
func DecodeBusinessReply(raw []byte) (BusinessReply, error) {
	var view BusinessReply
	if len(raw) > 256<<10 {
		return BusinessReply{}, fmt.Errorf("routing.reply_too_large")
	}
	if _, err := decode(raw, replySchema, &view); err != nil {
		return BusinessReply{}, err
	}
	for _, item := range view.Coverage {
		if (item.Stage == "excluded") != (item.Result == "excluded") ||
			(item.Stage != "ready" && item.Stage != "excluded" && item.Result != "unused") {
			return BusinessReply{}, fmt.Errorf("routing.reply_coverage_invalid")
		}
	}
	pages := 0
	for i, item := range view.Items {
		if item.Products != nil {
			if item.Kind != "productList" || !item.Products.Valid() {
				return BusinessReply{}, fmt.Errorf("routing.reply_products_invalid")
			}
			pages++
		}
		if item.Goal != fmt.Sprintf("goal_%02d", i+1) {
			return BusinessReply{}, fmt.Errorf("routing.reply_goal_order")
		}
	}
	if len(raw) > (16+pages*32)<<10 {
		return BusinessReply{}, fmt.Errorf("routing.reply_too_large")
	}
	if outcome, _ := BusinessOutcome(view.Items); outcome != view.Outcome {
		return BusinessReply{}, fmt.Errorf("routing.reply_outcome_mismatch")
	}
	return view, nil
}

// Digest 返回按对象键排序、保留数组顺序的 JSON 内容摘要。
func (p *Package) Digest() string { return p.digest }

// Revision 返回定义修订号，与合同主版本无关。
func (p *Package) Revision() int64 { return p.doc.Revision }

// DecodePackageJSON 只校验结构，发布前还须使用可信目录执行 Preflight。
func DecodePackageJSON(raw []byte) (*Package, error) {
	var p Package
	doc, err := decode(raw, packageSchema, &p.doc)
	if err != nil {
		return nil, err
	}
	normalized, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	p.digest = fmt.Sprintf("sha256:%x", sha256.Sum256(normalized))
	return &p, nil
}

// DecodePolicy 校验来自独立策略文件的约束。
func DecodePolicy(raw []byte) (Policy, error) {
	var p Policy
	if _, err := decode(raw, policySchema, &p); err != nil {
		return Policy{}, err
	}
	return p, nil
}

// DecodeResolverResult 严格校验只读判断返回值，不接受额外的执行参数。
func DecodeResolverResult(raw []byte) (ResolverResult, error) {
	if len(raw) > MaxResolverResultBytes {
		return ResolverResult{}, fmt.Errorf("routing.result_too_large")
	}
	var result ResolverResult
	if _, err := decode(raw, resultSchema, &result); err != nil {
		return ResolverResult{}, err
	}
	return result, nil
}

// DecodeDecision 仅校验传输结构，调用方须另行比对可信快照。
func DecodeDecision(raw []byte) (*Decision, error) {
	var d Decision
	if _, err := decode(raw, decisionSchema, &d); err != nil {
		return nil, err
	}
	return &d, nil
}
