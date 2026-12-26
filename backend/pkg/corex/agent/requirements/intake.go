package requirements

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Intake is a source index, not a coverage decision. It deliberately contains
// neither the original text nor grants, tool parameters or executable targets.
const IntakeSchema = "powerx.requirement-intake/v1"

type Intake struct {
	Schema        string
	Task          uuid.UUID
	Revision      int64
	Plan, Message uuid.UUID
	Previous      *uuid.UUID `json:",omitempty"`
	SourceHash    string
	Kind          string
	Target        *Fragment `json:",omitempty"`
	Active        []Fragment
	Changes       []Change `json:",omitempty"`
}

type Fragment struct {
	ID                           uuid.UUID
	Message                      uuid.UUID
	Start, End                   int    // UTF-8 bytes, half-open. Form fields use Path instead.
	Path                         string `json:",omitempty"`
	Kind, Necessity, Fingerprint string
	Negative                     bool `json:",omitempty"`
}

type Change struct {
	Item       uuid.UUID
	Reason     string
	Start, End int
}

var ErrIntake = errors.New("requirements.invalid_intake")

var (
	clauses = regexp.MustCompile(`[^,，;；。！？!?\r\n]+`)
	// 带明确主语的核对问句独立记录，不能撤销上轮审批或继承写入意图。
	recheckQuestion = regexp.MustCompile(`^再核对[\p{Han}a-zA-Z0-9_-]{1,64}是否[\p{Han}a-zA-Z0-9_-]{1,64}[？?。]?$`)
	follow          = regexp.MustCompile(`^(?:(?:可以|好的|算了)[，, ]*)?(?:补充|再加|还要|另外加|加上|只要|只看|只给|只预览|仅限|不要|不含|排除|去掉|改成|改为|改按|换成|更正|撤回|取消|先不按|不按|再核对)`)
	edit            = regexp.MustCompile(`^(?:改成|改为|改按|换成|更正)`)
	remove          = regexp.MustCompile(`^(?:撤回|取消|去掉|先不按|不按)`)
	negative        = regexp.MustCompile(`^(?:不要|不含|排除|禁止|不允许|不能|别|无需|不需要)`)
	// Only syntactic roles. Domain interpretation and coverage need a separate,
	// verified binding. A range or rank here is not permission to run a query.
	roles = []struct {
		kind    string
		pattern *regexp.Regexp
	}{
		{"scope", regexp.MustCompile(`我能查看的|我有权查看的|当前可见的`)},
		{"window", regexp.MustCompile(`(?:最近|过去|近)\s*[0-9一二三四五六七八九十百]+\s*(?:天|周|个月|小时)`)},
		{"order", regexp.MustCompile(`(?:最近更新(?:时间)?|[\p{Han}a-zA-Z0-9_]{1,24}排序)`)},
		{"limit", regexp.MustCompile(`(?:前|最近|最新|给我看|显示|列出)\s*[0-9一二两三四五六七八九十百]+\s*(?:件|条|个|款|种)`)},
	}
	targetNoun = regexp.MustCompile(`^[\p{Han}]{2,6}$`)
	rank       = regexp.MustCompile(`按\s*(?:(?:最近|过去|近)?\s*[0-9一二三四五六七八九十百]+\s*(?:天|周|个月|小时))?([\p{Han}a-zA-Z_]{1,20}?)(?:列出|排名|排序|$)`)
)

func fingerprint(s string) string {
	hash := sha256.Sum256([]byte(s))
	return hex.EncodeToString(hash[:])
}

func NewIntake(plan, message uuid.UUID, sourceHash string) *Intake {
	return &Intake{Schema: IntakeSchema, Task: plan, Revision: 1, Plan: plan, Message: message, SourceHash: sourceHash, Kind: "new"}
}

// CaptureForm indexes registered action fields only. Never retain submitted
// values or interpret a form as a continuation of an earlier chat turn.
func (r *Intake) CaptureForm(keys []string) error {
	if len(keys) > 63 {
		return ErrIntake
	}
	r.Kind = "form"
	slices.Sort(keys)
	r.Active = append(r.Active, Fragment{ID: uuid.New(), Message: r.Message, Path: "/action", Kind: "action", Necessity: "required", Fingerprint: r.SourceHash})
	for _, key := range keys {
		if len(key) > 128 || !utf8.ValidString(key) || strings.ContainsRune(key, 0) {
			return ErrIntake
		}
		path := "/inputs/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
		r.Active = append(r.Active, Fragment{ID: uuid.New(), Message: r.Message, Path: path, Kind: "field", Necessity: "unknown", Fingerprint: fingerprint(path)})
	}
	return nil
}

func (r *Intake) add(kind, necessity string, neg bool, start, end int, key string) {
	hash := fingerprint(key)
	for _, old := range r.Active {
		if old.Kind == kind && old.Fingerprint == hash && old.Negative == neg && old.Necessity == necessity {
			r.Changes = append(r.Changes, Change{old.ID, "repeated", start, end})
			return
		}
	}
	r.Active = append(r.Active, Fragment{ID: uuid.New(), Message: r.Message, Kind: kind, Necessity: necessity, Negative: neg, Start: start, End: end, Fingerprint: hash})
}

// Only an unambiguous prior clause can be replaced. A new clause in the
// same message is never silently removed by another clause.
func (r *Intake) retire(kind, key, reason string, start, end int) bool {
	match := -1
	for i, f := range r.Active {
		if f.Message == r.Message || (kind != "" && f.Kind != kind) || (key != "" && f.Fingerprint != fingerprint(key)) {
			continue
		}
		if match >= 0 {
			return false
		}
		match = i
	}
	if match < 0 {
		return false
	}
	old := r.Active[match]
	r.Changes = append(r.Changes, Change{old.ID, reason, start, end})
	r.Active = slices.Delete(r.Active, match, match+1)
	// Only a window immediately attached to the original ranking
	// expression goes away with it. Independent ranges must survive.
	if old.Kind == "order" {
		for n, f := range r.Active {
			if f.Kind == "window" && f.Message == old.Message && f.End == old.Start {
				r.Changes = append(r.Changes, Change{f.ID, "superseded", start, end})
				r.Active = slices.Delete(r.Active, n, n+1)
				break
			}
		}
	}
	return true
}

// UndoLast restores only the source fragments from the previous verified
// snapshot. The new turn has its own identity, never the old decisions.
func (r *Intake) UndoLast(text string, last, before *Intake) error {
	if strings.TrimSpace(text) != "撤回上一条" || len(text) > 64<<10 || last == nil || last.Schema != IntakeSchema || last.Previous == nil || before == nil || before.Schema != IntakeSchema ||
		*last.Previous != before.Plan || last.Task != before.Task || last.Revision != before.Revision+1 || last.Message == r.Message || last.Revision >= 1<<62 {
		return ErrIntake
	}
	r.Task, r.Revision, r.Previous, r.Kind = last.Task, last.Revision+1, &last.Plan, "edit"
	r.Target, r.Active = before.Target, slices.Clone(before.Active)
	diff := func(old, current []Fragment, reason string) {
		for _, f := range old {
			if !slices.ContainsFunc(current, func(c Fragment) bool { return c.ID == f.ID }) {
				r.Changes = append(r.Changes, Change{f.ID, reason, 0, len(text)})
			}
		}
	}
	diff(last.Active, before.Active, "withdrawn")
	diff(before.Active, last.Active, "restored")
	return nil
}

// CaptureText receives only the immediately preceding, authenticated revision.
// A new standalone request starts a different task even within one session.
func (r *Intake) CaptureText(text string, prior *Intake, answer bool) error {
	if len(text) > 64<<10 || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return ErrIntake
	}
	continuing := follow.MatchString(strings.TrimSpace(text)) || answer
	if !answer && recheckQuestion.MatchString(strings.TrimSpace(text)) {
		r.Kind = "recheck"
		continuing = false
	}
	if continuing {
		// A standalone filtered query can still use the normal selector.
		if !strings.HasPrefix(strings.TrimSpace(text), "只看") && !strings.HasPrefix(strings.TrimSpace(text), "只要") {
			r.Kind = "unresolved"
		}
		if prior != nil && prior.Schema == IntakeSchema && prior.Kind != "form" && prior.Message != r.Message && prior.Revision > 0 && prior.Revision < 1<<62 {
			r.Task, r.Revision, r.Previous, r.Kind = prior.Task, prior.Revision+1, &prior.Plan, "edit"
			r.Active = slices.Clone(prior.Active)
			r.Target = prior.Target
		}
	}
	if strings.TrimSpace(text) == "撤回上一条" && r.Previous != nil && len(prior.Changes) == 0 {
		for i := len(r.Active) - 1; i >= 0; i-- {
			if r.Active[i].Message == prior.Message {
				r.Changes = append(r.Changes, Change{r.Active[i].ID, "withdrawn", 0, len(text)})
				r.Active = slices.Delete(r.Active, i, i+1)
			}
		}
		if len(r.Changes) > 0 {
			return nil
		}
	}
	if answer && r.Previous != nil {
		r.Kind = "answer"
		r.add("answer", "required", false, 0, len(text), text)
	} else {
		spans := clauses.FindAllStringIndex(text, 65)
		if len(spans) > 64 {
			return ErrIntake
		}
		for _, span := range spans {
			raw := text[span[0]:span[1]]
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			start := span[0] + strings.Index(raw, s)
			if continuing && len(spans) > 1 && (s == "可以" || s == "好的" || s == "算了") {
				continue
			}
			r.captureClause(s, start)
		}
	}
	if len(r.Active) == 0 && len(r.Changes) == 0 {
		r.add("unresolved", "unknown", false, 0, len(text), text)
	}
	if len(r.Active) > 64 || len(r.Changes) > 128 {
		return ErrIntake
	}
	return nil
}

func (r *Intake) captureClause(s string, base int) {
	end := base + len(s)
	if remove.MatchString(s) {
		key := strings.TrimSpace(remove.ReplaceAllString(s, ""))
		if strings.HasSuffix(key, "排序") {
			key = strings.TrimPrefix(strings.TrimSuffix(key, "排序"), "按")
			if key != "" && r.retire("order", key, "withdrawn", base, end) {
				return
			}
		} else if key != "" && r.retire("", key, "withdrawn", base, end) {
			return
		}
		r.add("unresolved", "unknown", true, base, end, s)
		return
	}
	if strings.HasPrefix(s, "可选") || strings.HasPrefix(s, "如果方便") {
		r.add("unresolved", "optional", false, base, end, s)
		return
	}
	if negative.MatchString(s) {
		r.add("exclusion", "required", true, base, end, s)
		return
	}
	if strings.HasPrefix(s, "如果") || strings.HasPrefix(s, "当") || strings.HasPrefix(s, "若") {
		r.add("condition", "required", false, base, end, s)
		return
	}
	filter := edit.ReplaceAllString(s, "")
	if strings.HasPrefix(filter, "只要") || strings.HasPrefix(filter, "仅限") || strings.HasPrefix(filter, "只看") {
		if filter != s {
			r.retire("filter", "", "replaced", base, end)
		}
		r.add("filter", "required", false, base, end, filter)
		return
	}
	changed := edit.MatchString(s)
	spans := make([][2]int, 0, 4)
	add := func(kind string, i, j int) {
		for _, x := range spans {
			if i < x[1] && j > x[0] {
				return
			}
		}
		spans = append(spans, [2]int{i, j})
		if changed || (r.Kind == "edit" && kind == "limit" && strings.HasPrefix(s, "先给我看")) {
			r.retire(kind, "", "replaced", base+i, base+j)
		}
		r.add(kind, "required", false, base+i, base+j, s[i:j])
	}
	for _, x := range rank.FindAllStringSubmatchIndex(s, 65) {
		add("order", x[2], x[3])
	}
	for _, role := range roles {
		for _, x := range role.pattern.FindAllStringIndex(s, 65) {
			add(role.kind, x[0], x[1])
		}
	}
	if len(spans) == 0 {
		r.add("unresolved", "unknown", false, base, end, s)
		return
	}
	// Keep any text not consumed by the recognized slots. Even when an
	// adjacent constraint matches, an unknown request must remain traceable.
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	cursor := 0
	for _, x := range append(spans, [2]int{len(s), len(s)}) {
		rest := strings.TrimSpace(s[cursor:x[0]])
		if x[0] == len(s) && r.Target == nil && targetNoun.MatchString(rest) && slices.ContainsFunc(r.Active, func(f Fragment) bool { return f.Message == r.Message && f.Kind == "limit" && f.End == base+cursor }) {
			r.Target = &Fragment{ID: uuid.New(), Message: r.Message, Kind: "target", Necessity: "unknown", Start: base + cursor, End: end, Fingerprint: fingerprint(rest)}
		} else if rest != "" && rest != "按" && rest != "列出" && rest != "改按" && rest != "改成按" && rest != "先" && rest != "的" && rest != "排序" {
			r.add("unresolved", "unknown", false, base+cursor, base+x[0], rest)
		}
		cursor = x[1]
	}
}
