package requirements

import (
	"crypto/sha256"
	"errors"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Preflight 只比较可信上下文、需求和资源。非法输入整体拒绝，正常业务缺口逐项返回。
func Preflight(ctx Context, revisionJSON, snapshotJSON []byte) (*Report, error) {
	if len(ctx.Text) > 64<<10 || !utf8.ValidString(ctx.Text) ||
		len(revisionJSON) > 256<<10 || len(snapshotJSON) > 1<<20 {
		return nil, errors.New("coverage.invalid_input")
	}
	if ctx.RevisionSHA256 != sha256.Sum256(revisionJSON) || ctx.SnapshotSHA256 != sha256.Sum256(snapshotJSON) {
		return nil, errors.New("coverage.digest_mismatch")
	}
	var rev revision
	var snap snapshot
	if err := decode("revision", revisionJSON, &rev); err != nil {
		return nil, err
	}
	if err := decode("snapshot", snapshotJSON, &snap); err != nil {
		return nil, err
	}
	if rev.Task != ctx.Task || rev.Revision != ctx.Revision || rev.Source != ctx.Source || snap.Snapshot != ctx.Snapshot {
		return nil, errors.New("coverage.scope_mismatch")
	}

	terms, err := indexTerms(snap)
	if err != nil {
		return nil, err
	}

	report := &Report{
		Schema: "powerx.coverage/v1", Task: rev.Task, Revision: rev.Revision,
		Source: rev.Source, Snapshot: snap.Snapshot, Items: make([]Decision, len(rev.Items)),
		Counts: make(map[string]int),
	}
	positions := make(map[string]int, len(rev.Items))
	for i, item := range rev.Items {
		if _, seen := positions[item.ID]; seen {
			return nil, errors.New("coverage.duplicate_item")
		}
		positions[item.ID] = i
		// v1 仅支持单份材料中的唯一逐字引文。重复出现时需提供更完整的片段。
		start := strings.Index(ctx.Text, item.Quote)
		if start < 0 || strings.TrimSpace(item.Quote) == "" || strings.LastIndex(ctx.Text, item.Quote) != start {
			return nil, errors.New("coverage.source_mismatch")
		}
		d := &report.Items[i]
		d.ID, d.StartByte, d.EndByte = item.ID, start, start+len(item.Quote)
		d.Status, d.Reason, d.Level = assess(item, terms[item.Term])
	}
	if err := dependencies(rev.Items, positions, report.Items); err != nil {
		return nil, err
	}
	// 不把全部不适用或没有必要项的空判断报告为覆盖成功。
	required, ready := 0, 0
	for i, item := range rev.Items {
		status := report.Items[i].Status
		report.Counts[status]++
		if !item.Required || status == "not_applicable" {
			continue
		}
		required++
		if status == "ready" {
			ready++
		}
	}
	report.RequiredCovered = required > 0 && required == ready
	return report, nil
}

func indexTerms(snap snapshot) (map[string]term, error) {
	terms := make(map[string]term, len(snap.Terms))
	for _, t := range snap.Terms {
		if _, exists := terms[t.Term]; exists {
			return nil, errors.New("coverage.duplicate_term")
		}
		if b := t.Binding; b != nil && b.Unit != "enum" {
			if !b.accepts(b.Min) || !b.accepts(b.Max) {
				return nil, errors.New("coverage.invalid_range")
			}
		}
		terms[t.Term] = t
	}
	return terms, nil
}

func assess(item requirement, t term) (status, reason, level string) {
	switch {
	case t.Term == "":
		// 不可见和目录未收录不可区分，禁止推断为研发缺口。
		return "blocked", "unavailable", ""
	case t.ExcludedBy != "":
		return "not_applicable", "excluded", ""
	case t.Blocker == "ambiguous":
		return "needs_input", "ambiguous", ""
	case t.Blocker != "":
		return "blocked", t.Blocker, ""
	case t.Extension != "":
		return "needs_extension", "missing_consumer", t.Extension
	case item.Unit != t.Binding.Unit:
		return "needs_input", "unit_mismatch", ""
	case item.Value == "":
		return "needs_input", "missing_value", "L1"
	case !t.Binding.accepts(item.Value):
		if t.Binding.Unit != "enum" {
			return "needs_input", "invalid_number", ""
		}
		return "needs_extension", "unsupported_value", ""
	default:
		return "ready", "matched", "L0"
	}
}

// 只接受有界的十进制字面量，禁止隐式换算、舍入、指数或分数输入。
var decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,17})([.][0-9]{1,12})?$`)

func (b *binding) accepts(value string) bool {
	if b.Unit == "enum" {
		return slices.Contains(b.Values, value)
	}
	if !decimal.MatchString(value) || (b.Integer && strings.Contains(value, ".")) {
		return false
	}
	x, _ := new(big.Rat).SetString(value)
	minimum, _ := new(big.Rat).SetString(b.Min)
	maximum, _ := new(big.Rat).SetString(b.Max)
	return x.Cmp(minimum) >= 0 && x.Cmp(maximum) <= 0
}

// 先检查全部边再给出结论。按依赖顺序计算，但输出始终保留原文顺序。
// 本项自身的障碍优先，同时保留所有未满足的直接前置项。
func dependencies(items []requirement, positions map[string]int, decisions []Decision) error {
	const (
		visiting = 1
		done     = 2
	)
	state := make([]int, len(items))
	var visit func(int) error
	visit = func(i int) error {
		switch state[i] {
		case visiting:
			return errors.New("coverage.cyclic_dependency")
		case done:
			return nil
		}
		state[i] = visiting
		d := &decisions[i]
		for _, ref := range items[i].DependsOn {
			j, ok := positions[ref]
			if !ok {
				return errors.New("coverage.unknown_dependency")
			}
			if err := visit(j); err != nil {
				return err
			}
			if decisions[j].Status != "ready" && d.Status != "not_applicable" {
				d.BlockedBy = append(d.BlockedBy, ref)
			}
		}
		if d.Status == "ready" && len(d.BlockedBy) > 0 {
			d.Status, d.Reason = "blocked", "dependency"
		}
		state[i] = done
		return nil
	}
	for i := range items {
		if err := visit(i); err != nil {
			return err
		}
	}
	return nil
}
