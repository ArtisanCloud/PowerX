package requirements

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerX/pkg/utils"
)

type scenario struct {
	Case     string          `json:"case"`
	Text     string          `json:"text"`
	Rev      json.RawMessage `json:"revision"`
	Snapshot string          `json:"snapshot"`
	Expected struct {
		Covered bool                 `json:"required_covered"`
		Items   map[string][3]string `json:"items"`
	} `json:"expected"`
}

func sample(t *testing.T, file string) (scenario, json.RawMessage, Context) {
	t.Helper()
	read := func(name string, target any) {
		raw, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := utils.DecodeStrictJSON(raw, target); err != nil {
			t.Fatal(err)
		}
	}
	var s scenario
	var catalog map[string]json.RawMessage
	read(file, &s)
	read("snapshots", &catalog)
	var rev revision
	if err := json.Unmarshal(s.Rev, &rev); err != nil {
		t.Fatal(err)
	}
	snap := catalog[s.Snapshot]
	return s, snap, Context{
		Task: rev.Task, Revision: rev.Revision, Source: rev.Source, Text: s.Text, Snapshot: s.Snapshot,
		RevisionSHA256: sha256.Sum256(s.Rev), SnapshotSHA256: sha256.Sum256(snap),
	}
}

func TestScenarios(t *testing.T) {
	for _, file := range []string{"e1_latest", "e1_sales", "s1_followup", "a1_delay"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			s, snap, ctx := sample(t, file)
			r, err := Preflight(ctx, s.Rev, snap)
			if err != nil {
				t.Fatal(err)
			}
			if r.RequiredCovered != s.Expected.Covered || len(r.Items) != len(s.Expected.Items) ||
				r.Task != ctx.Task || r.Source != ctx.Source || r.Revision != ctx.Revision || r.Snapshot != ctx.Snapshot {
				t.Fatalf("wrong scope, count or summary: %+v", r)
			}
			var rev revision
			if err := json.Unmarshal(s.Rev, &rev); err != nil {
				t.Fatal(err)
			}
			counts := make(map[string]int)
			for _, expected := range s.Expected.Items {
				counts[expected[0]]++
			}
			if !reflect.DeepEqual(counts, r.Counts) {
				t.Fatalf("counts: want %v, got %v", counts, r.Counts)
			}
			for i, item := range r.Items {
				got := [3]string{item.Status, item.Reason, item.Level}
				if got != s.Expected.Items[item.ID] || rev.Items[i].ID != item.ID ||
					s.Text[item.StartByte:item.EndByte] != rev.Items[i].Quote {
					t.Fatalf("%s item %d: %+v", s.Case, i, item)
				}
			}
			wire, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var copy Report
			if err = decode("report", wire, &copy); err != nil || !reflect.DeepEqual(r, &copy) {
				t.Fatalf("report round trip: %s %v", wire, err)
			}
			if file == "s1_followup" && !slices.Equal(r.Items[4].BlockedBy, []string{"policy", "loss"}) {
				t.Fatal("notification must retain both missing prerequisites")
			}
			if file == "e1_sales" && (!slices.Equal(r.Items[2].BlockedBy, []string{"window"}) ||
				!slices.Equal(r.Items[3].BlockedBy, []string{"order"})) {
				t.Fatal("lost ranking constraints")
			}
		})
	}
}

func TestUntrustedReferences(t *testing.T) {
	s, snapshotJSON, ctx := sample(t, "e1_latest")
	for _, field := range []string{"snapshot", "task", "revision", "source", "text", "ambiguous quote", "substitute consumer", "drop condition"} {
		t.Run(field, func(t *testing.T) {
			c, raw, snap := ctx, s.Rev, snapshotJSON
			switch field {
			case "snapshot":
				c.Snapshot = "other"
			case "task":
				c.Task = "other"
			case "revision":
				c.Revision++
			case "source":
				c.Source = "other"
			case "text":
				c.Text = "无效输入"
			case "ambiguous quote":
				c.Text += "最近更新"
			case "substitute consumer":
				snap = bytes.Replace(snap, []byte("catalog.list"), []byte("forged.list"), 1)
			case "drop condition":
				raw = bytes.Replace(raw, []byte("true"), []byte("false"), 1)
			}
			if r, err := Preflight(c, raw, snap); err == nil || r != nil {
				t.Fatal("untrusted input accepted")
			}
		})
	}
}

// 以更新后的可信摘要独立验证合同错误，不让摘要检查遮蔽语义错误。
func TestRejectInvalidContracts(t *testing.T) {
	s, snapshotJSON, ctx := sample(t, "e1_latest")
	for _, tc := range []struct {
		name             string
		snapshot         bool
		old, replacement string
	}{
		{"unknown version", false, "requirements/v1", "requirements/v2"},
		{"unknown required semantics", false, `"unit":"item"`, `"unit":"item","override":true`},
		{"consumer injection", false, `"unit":"item"`, `"unit":"item","binding":"external"`},
		{"case alias", false, `"required":true`, `"Required":true`},
		{"missing required flag", false, `,"required":true`, ""},
		{"duplicate key", false, `"required":true`, `"required":true,"required":false`},
		{"duplicate item", false, `"id":"order"`, `"id":"scope"`},
		{"unknown edge", false, `["order"]`, `["forged"]`},
		{"cycle", false, `["scope"]`, `["limit"]`},
		{"duplicate edge", false, `["scope"]`, `["scope","scope"]`},
		{"snapshot version", true, "consumers/v1", "consumers/v2"},
		{"missing binding", true, `"term":"sales.window","extension":"L5"`, `"term":"sales.window"`},
		{"duplicate term", true, "sales.window", "products.order"},
		{"ambiguous binding", true, `"binding":`, `"blocker":"denied","binding":`},
		{"unexpected target", true, `"kind":"rule"`, `"kind":"rule","endpoint":"https://invalid"`},
		{"invalid range", true, `"min":"1"`, `"min":"11"`},
		{"unbounded exponent", true, `"min":"1"`, `"min":"1e999"`},
		{"null consumer", true, `"extension":"L5"`, `"binding":null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, snap := ctx, s.Rev, snapshotJSON
			replace := func(input []byte) []byte {
				if !bytes.Contains(input, []byte(tc.old)) {
					t.Fatal("stale test mutation")
				}
				return bytes.Replace(input, []byte(tc.old), []byte(tc.replacement), 1)
			}
			if tc.snapshot {
				snap = replace(snap)
			} else {
				raw = replace(raw)
			}
			c.RevisionSHA256, c.SnapshotSHA256 = sha256.Sum256(raw), sha256.Sum256(snap)
			if got, err := Preflight(c, raw, snap); got != nil || err == nil {
				t.Fatalf("invalid contract accepted: %+v", got)
			}
		})
	}
}

func TestClosedJudgments(t *testing.T) {
	s, _, c := sample(t, "e1_latest")
	for _, tc := range []struct{ fact, status, reason, level string }{
		{"", "blocked", "unavailable", ""},
		{`"blocker":"denied"`, "blocked", "denied", ""},
		{`"blocker":"conflict"`, "blocked", "conflict", ""},
		{`"blocker":"approval"`, "blocked", "approval", ""},
		{`"blocker":"ambiguous"`, "needs_input", "ambiguous", ""},
		{`"excluded_by":"predicate-12"`, "not_applicable", "excluded", ""},
		{`"extension":"L3"`, "needs_extension", "missing_consumer", "L3"},
	} {
		fact := ""
		if tc.fact != "" {
			fact = `{"term":"products.scope",` + tc.fact + "}"
		}
		snap := []byte(`{"schema":"powerx.consumers/v1","snapshot":"products","terms":[` + fact + `]}`)
		c.SnapshotSHA256 = sha256.Sum256(snap)
		r, err := Preflight(c, s.Rev, snap)
		if err != nil {
			t.Fatal(err)
		}
		item := r.Items[0]
		if r.RequiredCovered || item.Status != tc.status || item.Reason != tc.reason || item.Level != tc.level {
			t.Errorf("%s: %+v", tc.fact, r)
		}
	}
}

func TestBoundsAndOrder(t *testing.T) {
	s, snap, c := sample(t, "e1_latest")
	for _, tc := range []struct{ old, replacement, reason string }{
		{`"value":"10",`, "", "missing_value"},
		{`"value":"10"`, `"value":"11"`, "invalid_number"},
		{`"value":"10"`, `"value":"9.9"`, "invalid_number"},
		{`"unit":"item"`, `"unit":"day"`, "unit_mismatch"},
	} {
		raw := bytes.Replace(s.Rev, []byte(tc.old), []byte(tc.replacement), 1)
		c.RevisionSHA256 = sha256.Sum256(raw)
		r, err := Preflight(c, raw, snap)
		if err != nil || r.RequiredCovered || r.Items[2].Reason != tc.reason {
			t.Fatalf("%s: %+v %v", tc.reason, r, err)
		}
	}

	s, snap, c = sample(t, "a1_delay")
	var rev revision
	if err := json.Unmarshal(s.Rev, &rev); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(rev.Items)
	raw, err := json.Marshal(rev)
	if err != nil {
		t.Fatal(err)
	}
	c.RevisionSHA256 = sha256.Sum256(raw)
	r, err := Preflight(c, raw, snap)
	if err != nil || r.Items[0].Reason != "dependency" || r.Items[0].ID != "compare" {
		t.Fatalf("forward dependent: %+v %v", r, err)
	}
}

func TestOptionalAndConditional(t *testing.T) {
	s, snap, ctx := sample(t, "e1_latest")
	var rev revision
	if err := json.Unmarshal(s.Rev, &rev); err != nil {
		t.Fatal(err)
	}
	rev.Items[2].Required = false
	rev.Items[2].Value = ""
	check := func(want bool) {
		t.Helper()
		raw, err := json.Marshal(rev)
		if err != nil {
			t.Fatal(err)
		}
		ctx.RevisionSHA256 = sha256.Sum256(raw)
		ctx.SnapshotSHA256 = sha256.Sum256(snap)
		r, err := Preflight(ctx, raw, snap)
		if err != nil || r.RequiredCovered != want {
			t.Fatalf("required_covered=%v: %+v %v", want, r, err)
		}
	}
	check(true)
	// 可选项仍可阻断显式依赖它的必要项。
	rev.Items[2].DependsOn = nil
	rev.Items[1].DependsOn = []string{"limit"}
	check(false)
	rev.Items = rev.Items[:1]
	snap = []byte(`{"schema":"powerx.consumers/v1","snapshot":"products","terms":[{"term":"products.scope","excluded_by":"predicate-2"}]}`)
	check(false)
}

func TestDecimalAndInputLimits(t *testing.T) {
	b := binding{Unit: "ratio", Min: "-0.5", Max: "0.8"}
	for _, v := range []string{"-0.5", "0", "0.799999999999", "0.8"} {
		if !b.accepts(v) {
			t.Errorf("valid %q rejected", v)
		}
	}
	for _, v := range []string{"0.800000000001", "0.8e0", "4/5", "+0.8", "-0.6"} {
		if b.accepts(v) {
			t.Errorf("invalid %q accepted", v)
		}
	}
	s, snap, ctx := sample(t, "e1_latest")
	for _, value := range []string{strings.Repeat("a", 65537), "\xff"} {
		ctx.Text = value
		if r, err := Preflight(ctx, s.Rev, snap); r != nil || err == nil {
			t.Fatal("invalid text accepted")
		}
	}
}

func TestVerificationShapeOnly(t *testing.T) {
	const input = `{"schema":"powerx.coverage-verification/v1","task":"t","revision":1,"source":"s","snapshot":"a","item":"wind","run":"r","plan_revision":"p","usage":"applied","outcome":"satisfied","evidence":["receipt"]}`
	for i, raw := range []string{
		input, strings.Replace(input, "applied", "unverified", 1),
		strings.Replace(input, "applied", "not_applied", 1),
		strings.Replace(input, `,"evidence":["receipt"]`, "", 1),
		strings.Replace(input, `["receipt"]`, "[]", 1),
	} {
		var result map[string]any
		if err := decode("verification", []byte(raw), &result); (err == nil) != (i == 0) {
			t.Errorf("case %d: %v", i, err)
		}
	}
}
