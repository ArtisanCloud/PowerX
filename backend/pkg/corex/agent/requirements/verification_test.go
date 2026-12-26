package requirements

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type airRun struct {
	in             Intake
	coverage       *BoundCoverage
	inputs, output map[string]any
	attempt        Attempt
	now            time.Time
	proof          Proof
}

func airFixture(t *testing.T, mode string, base *airRun, value int64) *airRun {
	t.Helper()
	in, p := bindSample(t, "a1_delay")
	return airRevision(t, mode, base, value, in, p)
}

func airRevision(t *testing.T, mode string, base *airRun, value int64, in Intake, p BindingPlan) *airRun {
	t.Helper()
	in.Active = slices.Clone(in.Active)
	p.Facts = slices.Clone(p.Facts)
	indexes := []int{0, 2, 3}
	inputs := map[string]any{"traffic": map[string]any{"growth": 20}, "stat": "mean", "reference": "baseline"}
	switch mode {
	case "wind":
		p.Terms[1] = Term{Term: "weather.crosswind", Binding: &Consumer{Kind: "capability", Ref: "simulation.run", Version: "1", Input: "/weather/crosswind_factor", Unit: "ratio", Min: "0", Max: "1"}}
		indexes = []int{0, 1, 2, 3}
		inputs["weather"] = map[string]any{"crosswind_factor": 0.8}
	case "volume":
		// Trusted fixture for the explicitly confirmed narrower revision.
		prior := in.Plan
		in.Plan, in.Message, in.Revision, in.Previous = uuid.New(), uuid.New(), 2, &prior
		in.SourceHash = fingerprint("可以，先只算航班量增加 20% 的影响")
		require.True(t, in.retire("wind", "", "withdrawn", 0, 0))
		p.Facts = slices.Delete(p.Facts, 1, 2)
		p.Facts[1].DependsOn = []uuid.UUID{p.Facts[0].Item}
		indexes = []int{0, 1, 2}
	case "base":
		in.Active = in.Active[2:3]
		p.Facts = p.Facts[2:3]
		p.Facts[0].DependsOn = nil
		indexes = []int{0}
		inputs = map[string]any{"stat": "mean"}
	}
	step := stepFor(t, p, "simulate", indexes...)
	for i := range step.Uses {
		step.Uses[i].Output = "/delay"
	}
	p.Steps = []StepBinding{step}
	c, err := Bind(in, p.Snapshot, []Node{{ID: step.Node, ReadOnly: true}}, p)
	require.NoError(t, err)
	scope := ExecutionScope{Tenant: uuid.New(), Agent: uuid.New(), Env: "test", Session: uuid.New(), ActorHash: fingerprint("member"), Run: uuid.New(), PlanRevision: uuid.New(), Snapshot: p.Snapshot, Task: in.Task, Plan: in.Plan, Revision: in.Revision}
	output := map[string]any{"delay": value}
	a := Attempt{ExecutionScope: scope, AttemptID: uuid.New(), Operation: uuid.New(), Receipt: uuid.New(), Step: step.Node, Object: uuid.New(), ObjectVersion: "2026.1", MethodHash: fingerprint("simulation.v1"), InputHash: hashJSON(inputs), OutputHash: hashJSON(output)}
	m := &Metric{Output: "/delay", Value: value, Unit: "seconds", ControlsHash: fingerprint("same schedule, seed and mean definition")}
	if base != nil {
		a.Session, a.Agent, a.Tenant, a.Object = base.attempt.Session, base.attempt.Agent, base.attempt.Tenant, base.attempt.Object
		m.BaselineReceipt = base.attempt.Receipt
	}
	now := time.Now().UTC()
	proof := Proof{ID: uuid.New(), Attempt: a, IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Minute), Metric: m}
	for _, r := range c.Steps[0].Uses {
		proof.Fields = append(proof.Fields, FieldProof{Reader: r, Usage: "applied", Outcome: "satisfied"})
	}
	return &airRun{in, c, inputs, output, a, now, proof}
}

func (f *airRun) check(p *Proof) *CheckedStep {
	return CheckStep(f.coverage.Steps[0], f.attempt, f.inputs, f.output, f.now.Add(-time.Minute), f.now, p)
}

func (f *airRun) report(t *testing.T, checks ...*CheckedStep) *VerificationReport {
	t.Helper()
	r, err := Summarize(f.in, f.coverage, f.attempt.ExecutionScope, checks...)
	require.NoError(t, err)
	require.Len(t, r.Items, len(f.in.Active))
	for _, item := range r.Items {
		raw, err := json.Marshal(item)
		require.NoError(t, err)
		var record Verification
		require.NoError(t, decode("verification", raw, &record))
		require.Equal(t, item, record)
	}
	return r
}

func TestT010Airside(t *testing.T) {
	base := airFixture(t, "base", nil, 600)
	baseline := base.check(&base.proof)
	require.True(t, base.report(t, baseline).RequiredSatisfied)
	in, p := bindSample(t, "a1_delay")
	blocked := airRevision(t, "blocked", base, 600, in, p)
	require.False(t, blocked.coverage.RequiredCovered)
	require.Nil(t, blocked.check(&blocked.proof))
	first := blocked.report(t)
	require.Equal(t, "not_applied", first.Items[1].Usage)
	require.Equal(t, map[string]int{"unsatisfied": 4}, first.Counts)
	volume := airRevision(t, "volume", base, 660, in, p)
	require.Equal(t, blocked.in.Plan, *volume.in.Previous)
	require.Equal(t, blocked.in.Active[1].ID, volume.in.Changes[0].Item)
	require.Len(t, blocked.in.Active, 4)
	check := volume.check(&volume.proof)
	report := volume.report(t, check)
	require.True(t, report.RequiredSatisfied)
	require.Equal(t, map[string]int{"satisfied": 3}, report.Counts)
	require.Len(t, volume.in.Changes, 1)
	delta, ok := Difference(baseline, check)
	require.True(t, ok)
	require.EqualValues(t, 60, delta)
	trial := airFixture(t, "wind", base, 600)
	missing := trial.proof
	missing.Fields = slices.Delete(slices.Clone(missing.Fields), 1, 2)
	for _, proof := range []*Proof{nil, &missing} {
		v := trial.check(proof)
		require.True(t, v.Fields[1].Passed)
		r := trial.report(t, v)
		require.False(t, r.RequiredSatisfied)
		require.Equal(t, "unverified", r.Items[1].Usage)
		require.Empty(t, r.Items[1].Evidence)
		require.Equal(t, "unverified", r.Items[3].Outcome)
		_, ok = Difference(baseline, v)
		require.False(t, ok)
	}
	v := trial.check(&trial.proof)
	r := trial.report(t, v)
	require.True(t, r.RequiredSatisfied)
	require.Equal(t, "applied", r.Items[1].Usage)
	delta, ok = Difference(baseline, v)
	require.True(t, ok)
	require.Zero(t, delta)
	trial.proof.Fields[1].Outcome = "unsatisfied"
	r = trial.report(t, trial.check(&trial.proof))
	require.Equal(t, "applied", r.Items[1].Usage)
	require.False(t, r.RequiredSatisfied)
	trial.proof.Fields[1].Usage = "not_applied"
	r = trial.report(t, trial.check(&trial.proof))
	require.Equal(t, "not_applied", r.Items[1].Usage)
	require.Equal(t, map[string]int{"satisfied": 1, "unsatisfied": 1, "unverified": 2}, r.Counts)
}

func TestT010RejectUnrelatedEvidence(t *testing.T) {
	f := airFixture(t, "wind", nil, 600)
	for name, change := range map[string]func(*Proof){
		"tenant":         func(p *Proof) { p.Tenant = uuid.New() },
		"agent":          func(p *Proof) { p.Agent = uuid.New() },
		"actor":          func(p *Proof) { p.ActorHash = fingerprint("other") },
		"session":        func(p *Proof) { p.Session = uuid.New() },
		"run":            func(p *Proof) { p.Run = uuid.New() },
		"plan":           func(p *Proof) { p.Plan = uuid.New() },
		"snapshot":       func(p *Proof) { p.Snapshot = uuid.New() },
		"revision":       func(p *Proof) { p.Revision++ },
		"plan_revision":  func(p *Proof) { p.PlanRevision = uuid.New() },
		"step":           func(p *Proof) { p.Step = "other" },
		"attempt":        func(p *Proof) { p.AttemptID = uuid.New() },
		"operation":      func(p *Proof) { p.Operation = uuid.New() },
		"receipt":        func(p *Proof) { p.Receipt = uuid.New() },
		"object_version": func(p *Proof) { p.ObjectVersion = "2026.2" },
		"method":         func(p *Proof) { p.MethodHash = fingerprint("unreviewed") },
		"version":        func(p *Proof) { p.Fields[1].Reader.Version = "2" },
		"path":           func(p *Proof) { p.Fields[1].Reader.Input = "/stat" },
		"output_path":    func(p *Proof) { p.Fields[1].Reader.Output = "/other" },
		"input":          func(p *Proof) { p.InputHash = fingerprint("other") },
		"output":         func(p *Proof) { p.OutputHash = fingerprint("other") },
		"expired":        func(p *Proof) { p.ExpiresAt = f.now },
		"future":         func(p *Proof) { p.IssuedAt = f.now.Add(time.Minute) },
		"stale":          func(p *Proof) { p.IssuedAt = f.now.Add(-time.Hour) },
		"duplicate":      func(p *Proof) { p.Fields[0] = p.Fields[1] },
		"invalid":        func(p *Proof) { p.Fields[1].Usage = "not_applied" },
	} {
		t.Run(name, func(t *testing.T) {
			p := f.proof
			p.Fields = slices.Clone(p.Fields)
			change(&p)
			v := f.check(&p)
			require.Nil(t, v.Metric)
			require.Equal(t, map[string]int{"unverified": 4}, f.report(t, v).Counts)
		})
	}
	verified := f.check(&f.proof)
	_, err := Summarize(f.in, f.coverage, f.attempt.ExecutionScope, verified, verified)
	require.Error(t, err)
	delete(f.inputs, "weather")
	f.attempt.InputHash = hashJSON(f.inputs)
	f.proof.Attempt = f.attempt
	v := f.check(&f.proof)
	require.False(t, v.Fields[1].Passed)
	require.Equal(t, "unverified", v.Fields[1].Usage)
	delete(f.output, "delay")
	f.attempt.OutputHash = hashJSON(f.output)
	f.proof.Attempt = f.attempt
	require.Equal(t, map[string]int{"unverified": 4}, f.report(t, f.check(&f.proof)).Counts)
}

func TestT010ComparableOutput(t *testing.T) {
	b := airFixture(t, "base", nil, 600)
	base := b.check(&b.proof)
	f := airFixture(t, "wind", b, 610)
	trial := f.check(&f.proof)
	_, ok := Difference(nil, trial)
	require.False(t, ok)
	for _, change := range []func(*CheckedStep){
		func(v *CheckedStep) { v.Metric.BaselineReceipt = uuid.New() },
		func(v *CheckedStep) { v.Metric.ControlsHash = fingerprint("different seed") },
		func(v *CheckedStep) { v.Metric.Unit = "minute" },
		func(v *CheckedStep) { v.Metric.Output = "/median" },
		func(v *CheckedStep) { v.MethodHash = fingerprint("different") },
		func(v *CheckedStep) { v.ObjectVersion = "2" },
		func(v *CheckedStep) { v.Run = base.Run },
		func(v *CheckedStep) { v.Tenant = uuid.New() },
		func(v *CheckedStep) { v.Receipt = base.Receipt },
		func(v *CheckedStep) { v.Metric.Value = math.MinInt64 },
	} {
		v := *trial
		m := *trial.Metric
		v.Metric = &m
		change(&v)
		_, ok := Difference(base, &v)
		require.False(t, ok)
	}
}

func TestT010MultipleReadersAndDuplicateReceipt(t *testing.T) {
	f := airFixture(t, "wind", nil, 600)
	first := f.check(&f.proof)
	second := *first
	second.Fields = slices.Clone(first.Fields)
	second.Step = "repeat"
	second.AttemptID, second.Operation, second.Receipt, second.ProofID = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	step := f.coverage.Steps[0]
	step.Node = second.Step
	f.coverage.Steps = append(f.coverage.Steps, step)
	require.False(t, f.report(t, first).RequiredSatisfied)
	report := f.report(t, first, &second)
	require.Equal(t, map[string]int{"satisfied": 4}, report.Counts)
	require.Len(t, report.Items[1].Evidence, 2)
	for _, modify := range []func(*CheckedStep){
		func(v *CheckedStep) { v.Receipt = first.Receipt },
		func(v *CheckedStep) { v.Operation = first.Operation },
		func(v *CheckedStep) { v.ProofID = first.ProofID },
		func(v *CheckedStep) { v.AttemptID = first.AttemptID },
		func(v *CheckedStep) { v.CheckedAt = v.ExpiresAt },
		func(v *CheckedStep) { v.Fields[0].Passed = false },
	} {
		copy := second
		copy.Fields = slices.Clone(second.Fields)
		modify(&copy)
		_, err := Summarize(f.in, f.coverage, f.attempt.ExecutionScope, first, &copy)
		require.Error(t, err)
	}
}
