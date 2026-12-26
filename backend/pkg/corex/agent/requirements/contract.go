// Package requirements 对已归一的需求修订和 Core 已授权快照进行离线预检。
// 本包不解析自由文本、不授予权限，也不返回可执行计划。
package requirements

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

// Context 由 Core 在同一租户、环境、主体与任务范围内提供。
// 摘要必须取自可信修订与快照记录，不能由待校验的提交者提供。
type Context struct {
	Task, Source, Text, Snapshot   string
	Revision                       int64
	RevisionSHA256, SnapshotSHA256 [sha256.Size]byte
}

// Report 是当前需求修订的诊断结果。RequiredCovered 只表示必要项的预检结论。
type Report struct {
	Schema          string         `json:"schema"`
	Task            string         `json:"task"`
	Revision        int64          `json:"revision"`
	Source          string         `json:"source"`
	Snapshot        string         `json:"snapshot"`
	RequiredCovered bool           `json:"required_covered"`
	Counts          map[string]int `json:"counts"`
	Items           []Decision     `json:"items"`
}

// Decision 以需求项 ID 关联修订，以 UTF-8 半开字节区间定位原文。
// 不公开原文、参数值、能力、权限或对象标识。
type Decision struct {
	ID        string   `json:"id"`
	StartByte int      `json:"start_byte"`
	EndByte   int      `json:"end_byte"`
	Status    string   `json:"status"`
	Reason    string   `json:"reason"`
	Level     string   `json:"level,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
}

type revision struct {
	Schema   string        `json:"schema"`
	Task     string        `json:"task"`
	Revision int64         `json:"revision"`
	Source   string        `json:"source"`
	Items    []requirement `json:"items"`
}

type requirement struct {
	ID        string   `json:"id"`
	Quote     string   `json:"quote"`
	Term      string   `json:"term"`
	Unit      string   `json:"unit"`
	Value     string   `json:"value,omitempty"`
	Required  bool     `json:"required"`
	DependsOn []string `json:"depends_on,omitempty"`
}

type snapshot struct {
	Schema   string `json:"schema"`
	Snapshot string `json:"snapshot"`
	Terms    []term `json:"terms"`
}

type term struct {
	Term       string   `json:"term"`
	Binding    *binding `json:"binding,omitempty"`
	Extension  string   `json:"extension,omitempty"`
	Blocker    string   `json:"blocker,omitempty"`
	ExcludedBy string   `json:"excluded_by,omitempty"`
}

type binding struct {
	Kind    string   `json:"kind"`
	Ref     string   `json:"ref"`
	Version string   `json:"version"`
	Input   string   `json:"input"`
	Unit    string   `json:"unit"`
	Values  []string `json:"values,omitempty"`
	Min     string   `json:"min,omitempty"`
	Max     string   `json:"max,omitempty"`
	Integer bool     `json:"integer,omitempty"`
}

//go:embed contracts/coverage.v1.schema.json
var contract []byte

var schemas = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	const base = "https://powerx.local/agent/coverage.v1.schema.json"
	c := jsonschema.NewCompiler()
	c.Draft = jsonschema.Draft2020
	c.LoadURL = func(string) (io.ReadCloser, error) {
		return nil, errors.New("coverage.external_schema_disabled")
	}
	if err := c.AddResource(base, bytes.NewReader(contract)); err != nil {
		return nil, err
	}
	out := make(map[string]*jsonschema.Schema)
	for _, name := range []string{"revision", "snapshot", "report", "verification"} {
		schema, err := c.Compile(base + "#/$defs/" + name)
		if err != nil {
			return nil, err
		}
		out[name] = schema
	}
	return out, nil
})

func decode(name string, raw []byte, dest any) error {
	all, err := schemas()
	if err != nil {
		return err
	}
	// 先检查原始对象与字段名，避免大小写别名、重复键和缺省布尔值。
	var doc map[string]any
	if utils.DecodeStrictJSON(raw, &doc) != nil || all[name].Validate(doc) != nil || json.Unmarshal(raw, dest) != nil {
		return errors.New("coverage.invalid_" + name)
	}
	return nil
}
