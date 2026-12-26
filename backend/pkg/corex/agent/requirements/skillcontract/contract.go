// Package skillcontract validates the portable, declarative portion of a Skill.
// Keep the Core and Framework copies identical. No grants or executable URLs
// are inferred from a declaration.
package skillcontract

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
)

const (
	Executor = "coverage_capability_v1"
	Key      = "x-powerx-coverage"
	Schema   = "powerx.skill-coverage/v1"
)

var (
	id      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	version = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	pointer = regexp.MustCompile(`^(/[A-Za-z_][A-Za-z0-9_]*)+$`)
	decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,17})([.][0-9]{1,12})?$`)
	invalid = errors.New("invalid skill coverage declaration")
)

type Object = map[string]any

func str(v any) string { s, _ := v.(string); return s }
func obj(v any) Object { m, _ := v.(Object); return m }

func only(m Object, keys ...string) bool {
	for key := range m {
		if !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

// Hash canonicalizes typed SDK fields and JSON objects to the same wire shape.
func Hash(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		return "", err
	}
	raw, err = json.Marshal(decoded)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}

// Digest computes the authoring pin over both schemas and all action targets.
// A missing marker is legal only for a legacy package.
func Digest(executor, input, output Object) (string, error) {
	_, declared := input[Key]
	_, pinned := executor["coverage_sha256"]
	if executor["type"] != Executor {
		if declared || pinned || strings.HasPrefix(str(executor["type"]), "coverage_") {
			return "", invalid
		}
		return "", nil
	}
	coverage := obj(input[Key])
	terms, _ := coverage["terms"].([]any)
	capability := str(executor["capability"])
	actions := obj(executor["action_map"])
	if coverage["schema"] != Schema || !only(coverage, "schema", "terms") || len(terms) < 1 || len(terms) > 256 ||
		!id.MatchString(capability) || !id.MatchString(str(executor["prepare_capability"])) || len(actions) == 0 ||
		input["type"] != "object" || output["type"] != "object" {
		return "", invalid
	}
	for name, target := range actions {
		if !id.MatchString(name) || target != capability {
			return "", invalid
		}
	}
	seen := map[string]bool{}
	enumValues := map[string][]any{}
	var pinnedVersion string
	for i, raw := range terms {
		term := obj(raw)
		name := str(term["term"])
		b := obj(term["binding"])
		_, required := term["required"].(bool)
		if !only(term, "term", "required", "binding", "depends_on", "output", "evidence", "references", "source", "when") ||
			!slices.Contains([]string{"task_input", "confirmed_form", "reviewed_document"}, str(term["source"])) ||
			!id.MatchString(name) || seen[name] || !required || term["evidence"] != "applied_input" ||
			property(output, str(term["output"])) == nil || b["kind"] != "capability" || b["ref"] != capability ||
			!version.MatchString(str(b["version"])) || (i > 0 && b["version"] != pinnedVersion) ||
			!validSlot(property(input, str(b["input"])), b) {
			return "", fmt.Errorf("%w: term %d", invalid, i)
		}
		pinnedVersion = str(b["version"])
		// Dependencies are in topological order. Reject cycles, duplicates and dangling references.
		if v, ok := term["depends_on"]; ok {
			list, ok := v.([]any)
			if !ok || len(list) > len(seen) {
				return "", invalid
			}
			used := map[string]bool{}
			for _, dep := range list {
				key := str(dep)
				if !seen[key] || used[key] {
					return "", invalid
				}
				used[key] = true
			}
		}
		// Conditions can only compare against a previously declared enum slot.
		if v, ok := term["when"]; ok {
			cond := obj(v)
			key, value := str(cond["term"]), str(cond["equals"])
			if !only(cond, "term", "equals") || !slices.Contains(enumValues[key], any(value)) {
				return "", invalid
			}
		}
		if values, ok := b["values"].([]any); ok {
			enumValues[name] = values
		}
		if v, ok := term["references"]; ok {
			refs, ok := v.([]any)
			if !ok || len(refs) == 0 || len(refs) > 32 {
				return "", invalid
			}
			for _, r := range refs {
				ref := obj(r)
				if !only(ref, "kind", "ref", "version") || !slices.Contains([]string{"object", "rule", "workflow"}, str(ref["kind"])) ||
					!id.MatchString(str(ref["ref"])) || !version.MatchString(str(ref["version"])) {
					return "", invalid
				}
			}
		}
		seen[name] = true
	}
	return Hash(Object{"input_schema": input, "output_schema": output, "capability": capability, "prepare_capability": executor["prepare_capability"], "action_map": actions})
}

func Verify(executor, input, output Object) error {
	digest, err := Digest(executor, input, output)
	if err != nil {
		return err
	}
	if digest != "" && executor["coverage_sha256"] != digest {
		return errors.New("skill coverage digest missing or mismatched")
	}
	return nil
}

func property(schema Object, path string) Object {
	if len(path) > 256 || !pointer.MatchString(path) {
		return nil
	}
	for _, key := range strings.Split(path[1:], "/") {
		if schema["type"] != "object" {
			return nil
		}
		schema = obj(obj(schema["properties"])[key])
	}
	if str(schema["type"]) == "" {
		return nil
	}
	return schema
}

func validSlot(slot, b Object) bool {
	unit := str(b["unit"])
	if slot == nil || !id.MatchString(unit) {
		return false
	}
	if unit == "enum" {
		values, _ := b["values"].([]any)
		options, _ := slot["enum"].([]any)
		if !only(b, "kind", "ref", "version", "input", "unit", "values") || slot["type"] != "string" || len(values) == 0 || len(values) > 64 || len(options) != len(values) {
			return false
		}
		seen := map[string]bool{}
		for i, v := range values {
			key := str(v)
			if !id.MatchString(key) || seen[key] || options[i] != key {
				return false
			}
			seen[key] = true
		}
		return true
	}
	integer, ok := b["integer"].(bool)
	min, max := str(b["min"]), str(b["max"])
	if !only(b, "kind", "ref", "version", "input", "unit", "min", "max", "integer") || !ok ||
		(integer && slot["type"] != "integer") || (!integer && slot["type"] != "number") ||
		!decimal.MatchString(min) || !decimal.MatchString(max) {
		return false
	}
	lo, _ := new(big.Rat).SetString(min)
	hi, _ := new(big.Rat).SetString(max)
	if lo.Cmp(hi) > 0 || integer && (!lo.IsInt() || !hi.IsInt()) {
		return false
	}
	for key, want := range map[string]*big.Rat{"minimum": lo, "maximum": hi} {
		if v, present := slot[key]; present {
			n, ok := v.(float64)
			if !ok {
				return false
			}
			actual, ok := new(big.Rat).SetString(fmt.Sprint(n))
			if !ok || actual.Cmp(want) != 0 {
				return false
			}
		}
	}
	return true
}

// Fields projects the SDK and wire representations onto the same JSON types.
func Fields(executor, input, output any) (Object, Object, Object, error) {
	raw, err := json.Marshal([]any{executor, input, output})
	if err != nil {
		return nil, nil, nil, err
	}
	var fields [3]Object
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, nil, nil, err
	}
	return fields[0], fields[1], fields[2], nil
}
