package routing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// DecodePackageYAML 仅接受单文档、字符串键的 JSON 兼容 YAML。
// 在映射转为 Go map 之前检查标签和键，避免合并、别名或覆盖改变含义。
func DecodePackageYAML(raw []byte) (*Package, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("routing.yaml.invalid_utf8")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("routing.yaml: %w", err)
	}
	if len(doc.Content) != 1 {
		return nil, fmt.Errorf("routing.yaml.invalid_document")
	}
	if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("routing.yaml.trailing_document")
	}
	value, err := yamlValue(doc.Content[0], 0)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return DecodePackageJSON(data)
}

func yamlValue(node *yaml.Node, depth int) (any, error) {
	if depth > 128 || node.Anchor != "" || node.Kind == yaml.AliasNode {
		return nil, fmt.Errorf("routing.yaml.unsupported_node: line %d", node.Line)
	}
	switch {
	case node.Kind == yaml.MappingNode && node.Tag == "!!map":
		obj := make(map[string]any, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Anchor != "" {
				return nil, fmt.Errorf("routing.yaml.invalid_key: line %d", key.Line)
			}
			if _, exists := obj[key.Value]; exists {
				return nil, fmt.Errorf("routing.yaml.duplicate_key: line %d", key.Line)
			}
			v, err := yamlValue(node.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			obj[key.Value] = v
		}
		return obj, nil
	case node.Kind == yaml.SequenceNode && node.Tag == "!!seq":
		values := make([]any, len(node.Content))
		for i, child := range node.Content {
			v, err := yamlValue(child, depth+1)
			if err != nil {
				return nil, err
			}
			values[i] = v
		}
		return values, nil
	case node.Kind == yaml.ScalarNode:
		switch node.Tag {
		case "!!str":
			return node.Value, nil
		case "!!int":
			// v1 仅修订号是整数，拒绝不同 YAML 解析器可能按八进制读取的 010 等写法。
			v, err := strconv.ParseInt(node.Value, 10, 64)
			if err != nil || strconv.FormatInt(v, 10) != node.Value {
				return nil, fmt.Errorf("routing.yaml.invalid_integer: line %d", node.Line)
			}
			return v, nil
		case "!!bool", "!!null":
			var v any
			if err := node.Decode(&v); err != nil {
				return nil, fmt.Errorf("routing.yaml.invalid_scalar: line %d", node.Line)
			}
			return v, nil
		}
	}
	return nil, fmt.Errorf("routing.yaml.unsupported_tag: line %d", node.Line)
}
