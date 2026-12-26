package skillcontract

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// QueryPolicy describes a read already bound by the host. It never supplies
// executable endpoints, authorization, SQL, expressions or user arguments.
type QueryPolicy struct {
	Schema        string   `json:"schema"`
	Skill         string   `json:"skill"`
	Version       string   `json:"version"`
	Target        string   `json:"target"`
	Scope         string   `json:"scope"`
	Mode          string   `json:"mode"`
	Input         string   `json:"input"`
	Order         []string `json:"order"`
	Filters       []string `json:"filters"`
	Output        []string `json:"output"`
	Maximum       int      `json:"maximum,omitempty"`
	Default       int      `json:"default,omitempty"`
	CountOnly     bool     `json:"count_only,omitempty"`
	Unsupported   []string `json:"unsupported,omitempty"`
	MaximumLength int      `json:"maximum_length,omitempty"`
}

// ParseQuery requires an independently reviewed byte digest. The flat object
// is closed, including spelling, duplicate keys and fields for other modes.
func ParseQuery(raw []byte, pin, skill, release, target string) (QueryPolicy, error) {
	var p QueryPolicy
	if len(raw) > 16384 || !utf8.Valid(raw) || fmt.Sprintf("%x", sha256.Sum256(raw)) != pin || json.Unmarshal(raw, &p) != nil ||
		p.Schema != "powerx.query-policy/v1" || p.Skill != skill || p.Version != release || p.Target != target || p.Scope != "authorized" ||
		!id.MatchString(skill) || !version.MatchString(release) || !id.MatchString(target) || !id.MatchString(p.Input) ||
		p.Order == nil || p.Filters == nil || len(p.Output) == 0 || len(p.Output) > 32 {
		return QueryPolicy{}, invalid
	}
	canonical, err := json.Marshal(p)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(canonical, &fields) != nil {
		return QueryPolicy{}, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return QueryPolicy{}, invalid
	}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		var value json.RawMessage
		if err != nil || !ok || fields[key] == nil || dec.Decode(&value) != nil {
			return QueryPolicy{}, invalid
		}
		delete(fields, key)
	}
	if len(fields) != 0 {
		return QueryPolicy{}, invalid
	}
	for i, path := range p.Output {
		if !id.MatchString(path) || slices.Contains(p.Output[:i], path) {
			return QueryPolicy{}, invalid
		}
	}
	switch p.Mode {
	case "latest":
		if p.Maximum < 1 || p.Maximum > 100 || p.Default < 1 || p.Default > p.Maximum || p.MaximumLength != 0 || !p.CountOnly ||
			len(p.Filters) != 0 || len(p.Order) != 2 || !strings.HasSuffix(p.Order[0], ":desc") || !id.MatchString(strings.TrimSuffix(p.Order[0], ":desc")) ||
			p.Order[1] != "id:asc" || !slices.Contains(p.Output, "total") || !slices.Contains(p.Output, "items."+strings.TrimSuffix(p.Order[0], ":desc")) ||
			len(p.Unsupported) == 0 || len(p.Unsupported) > 128 {
			return QueryPolicy{}, invalid
		}
		for i, s := range p.Unsupported {
			if len(s) == 0 || len(s) > 64 || strings.ToLower(strings.TrimSpace(s)) != s || slices.Contains(p.Unsupported[:i], s) {
				return QueryPolicy{}, invalid
			}
		}
	case "exact":
		if len(p.Order) != 0 || !slices.Equal(p.Filters, []string{p.Input + ":eq"}) || p.MaximumLength < 1 || p.MaximumLength > 512 ||
			p.Maximum != 0 || p.Default != 0 || p.CountOnly || len(p.Unsupported) != 0 {
			return QueryPolicy{}, invalid
		}
	default:
		return QueryPolicy{}, invalid
	}
	return p, nil
}

// VerifySchemas validates the business projection against the two pinned
// schemas. Receipt metadata is never implicitly added to public fields.
func (p QueryPolicy) VerifySchemas(input, output Object) error {
	if input["type"] != "object" || output["type"] != "object" || input["additionalProperties"] != false || output["additionalProperties"] != false ||
		len(obj(input["properties"])) != 1 {
		return invalid
	}
	slot := property(input, "/"+p.Input)
	switch p.Mode {
	case "latest":
		items := property(output, "/items")
		if slot["type"] != "integer" || slot["minimum"] != float64(1) || slot["maximum"] != float64(p.Maximum) || slot["default"] != float64(p.Default) ||
			items["type"] != "array" || items["maxItems"] != float64(p.Maximum) || obj(items["items"])["additionalProperties"] != false {
			return invalid
		}
	case "exact":
		required, _ := input["required"].([]any)
		if slot["type"] != "string" || slot["minLength"] != float64(1) || slot["maxLength"] != float64(p.MaximumLength) || len(required) != 1 || required[0] != p.Input {
			return invalid
		}
	default:
		return invalid
	}
	for _, path := range p.Output {
		node := output
		for _, key := range strings.Split(path, ".") {
			if node["type"] == "array" {
				node = obj(node["items"])
			}
			required, _ := node["required"].([]any)
			if node["type"] != "object" || !slices.Contains(required, any(key)) {
				return invalid
			}
			node = obj(obj(node["properties"])[key])
			if node == nil {
				return invalid
			}
		}
		if node["type"] == "array" || node["type"] == "object" {
			return invalid
		}
	}
	return nil
}
