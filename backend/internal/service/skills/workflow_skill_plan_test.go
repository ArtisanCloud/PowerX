package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	archive "github.com/ArtisanCloud/PowerX/internal/service/agent_evidence"
	wf "github.com/ArtisanCloud/PowerX/internal/service/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	sm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	wm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type stockPlan struct {
	dependencyFixture
	ctx         context.Context
	service     *wf.Service
	steps       []wf.StepDefinition
	reads, sums atomic.Int32
	hook        func(context.Context)
	readHook    func(context.Context) error
}

func newStockPlan(t *testing.T) *stockPlan {
	t.Helper()
	t.Setenv("POWERX_ENV", "dev")
	f := newDependencyFixture(t)
	db := f.db
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	p := &stockPlan{dependencyFixture: f, ctx: w1Member(t, f)}
	sum := f
	sum.tool.ToolKey = "com.example.inventory.total"
	sum.tool.Binding.CapabilityUUID = uuid.NewString()
	sum.tool.Binding.ContractUUID = uuid.NewString()
	sum.tool.InputSchema.ID = "inventory.total.input/v2"
	sum.tool.InputSchema.SHA256 = "sha256:" + strings.Repeat("d", 64)
	registerFixtureTool(t, db, f.tenant, f.agent, sum.tool)
	f.checks.options.PinnedTools = func(ctx context.Context, in DependencyCheckInput, tool ToolDependencyV2, snap *repo.ToolCapabilitySnapshot) error {
		if (tool != f.tool && tool != sum.tool) || snap.Registration.Version != 1 {
			return fmt.Errorf("pin mismatch")
		}
		return nil
	}
	repository := repo.NewSkillDefinitionRepository(db)
	defs := NewDefinitionService(repository, f.checks)
	source := createAgentAuthoringSource(t, defs, f.tenant, f.member)
	publish := func(name string, fixture dependencyFixture) string {
		draft, rev, err := defs.CreateDraft(p.ctx, CreateDefinitionDraftInput{TenantUUID: f.tenant, SkillID: name, DisplayNameI18n: map[string]string{"en-US": name}, DescriptionI18n: map[string]string{"en-US": name}, SourceKind: sm.SkillPackageSourceAgentAuthoring, PackageSourceUUID: source.UUID.String(), AuthorMemberUUID: f.member, Definition: fixture.definition()})
		require.NoError(t, err)
		_, _, err = defs.PublishCurrentRevision(p.ctx, PublishDefinitionInput{TenantUUID: f.tenant, DraftUUID: draft.UUID.String(), ArtifactURI: "local://fixture/" + name, Checksum: "sha256:fixture", UpdatedByMemberUUID: f.member})
		require.NoError(t, err)
		require.NoError(t, defs.CheckRunnableForAgent(p.ctx, f.tenant, name, "dev", f.agent.ID))
		require.NoError(t, db.Create(&agentmodel.AgentSkillBinding{Env: "dev", TenantUUID: &f.tenant, AgentID: f.agent.ID, SkillID: name, Enabled: true}).Error)
		return rev.UUID.String()
	}
	readRev, totalRev := publish("customer.stock", f), publish("customer.total", sum)
	tools := evidence.NewToolService(evidence.ToolServiceOptions{Capability: p.prepare})
	runtime := NewDefinitionInvokeService(repository, NewManifestExecutor(ManifestExecutorOptions{Dependencies: f.checks, EvidenceStore: archive.NewService(db), Tools: tools}), nil)
	p.service = wf.NewService(db, wf.ServiceOptions{SkillInvoker: NewWorkflowSkillInvoker(db, runtime)})
	node := func(id, skill, rev string, parents, next []string) wf.StepDefinition {
		return wf.StepDefinition{ID: id, Type: "system", NodeKind: "skill.invoke", DependsOn: parents, NextStepIDs: next,
			Config:        map[string]any{"agent_uuid": f.agent.UUID.String(), "skill_id": skill, "skill_version": rev, "entrypoint": "runbook.default", "input_path": "$.in", "output_path": "$.out", "skill_plan": map[string]any{"schema": wf.SkillPlanSchema, "timeout_ms": 3000}},
			OutputMapping: map[string]any{"balance": map[string]any{"as": "available", "scope": "stock", "unit": "piece"}}}
	}
	reads := []string{"east", "west"}
	start := wf.StepDefinition{ID: "start", NodeKind: "input.capture", Type: "system", NextStepIDs: reads, Config: map[string]any{"input_schema_ref": "stock", "source_policy": map[string]any{"structured": true}, "artifact_output_path": "$.in"}}
	p.steps = []wf.StepDefinition{start}
	for _, id := range reads {
		read := node(id, "customer.stock", readRev, []string{"start"}, []string{"sum"})
		read.InputMapping = map[string]any{"warehouse": map[string]any{"from": "{{task.start.output." + id + "}}", "scope": "warehouse", "unit": "1"}}
		p.steps = append(p.steps, read)
	}
	total := node("sum", "customer.total", totalRev, reads, []string{"end"})
	total.InputMapping = map[string]any{}
	for _, id := range reads {
		total.InputMapping[id] = map[string]any{"from": "{{task." + id + ".output.available}}", "scope": "stock", "unit": "piece"}
	}
	total.Config["skill_plan"].(map[string]any)["when"] = map[string]any{"field": "east", "op": "lt", "value": "10"}
	p.steps = append(p.steps, total, wf.StepDefinition{ID: "end", Type: "system", NodeKind: "workflow.end", DependsOn: []string{"sum"}})
	return p
}

func (p *stockPlan) prepare(ctx context.Context, id evidence.ToolRunIdentity, tool evidence.ToolDependency) (*evidence.BoundTool, error) {
	field := func(key string) evidence.SourceField {
		f := evidence.SourceField{FieldKey: key, LabelKey: key, DatumKind: "quantity", Unit: "piece", Scope: "stock", NumericString: true}
		if key == "warehouse" {
			f.Unit, f.Scope = "1", "warehouse"
		}
		return f
	}
	read := tool.ToolKey == p.tool.ToolKey
	input := map[string]evidence.SourceField{"/warehouse": field("warehouse")}
	if !read {
		input = map[string]evidence.SourceField{"/east": field("east"), "/west": field("west")}
	}
	output := map[string]evidence.SourceField{"/balance": field("balance")}
	return &evidence.BoundTool{
		Description:   evidence.ToolDescription{AgentUUID: p.agent.UUID.String(), InputFields: input, ResultFields: output, Labels: map[string]map[string]string{"en-US": {"warehouse": "Warehouse", "balance": "Balance", "east": "East", "west": "West"}}},
		Binding:       evidence.ToolInvocationBinding{Kind: "capability", RegistrationVersion: 1, AdapterID: "inventory-http", CatalogSHA256: "sha256:" + strings.Repeat("c", 64)},
		Authorization: evidence.ToolAuthorization{DecisionUUID: uuid.NewString(), SubjectUUID: reqctx.GetUserUUID(ctx), Actor: "admin_user"},
		ValidateRequest: func(ctx context.Context, raw []byte, inputs []evidence.ResolvedDatum) error {
			if len(inputs) != len(input) || reqctx.IsRoot(ctx) || reqctx.GetMemberUUID(ctx) != p.member || evidence.ToolAgentID(ctx) != p.agent.ID {
				return fmt.Errorf("wrong input or identity")
			}
			return nil
		},
		Invoke: func(ctx context.Context, raw []byte) ([]byte, error) {
			var args map[string]int
			if err := json.Unmarshal(raw, &args); err != nil {
				return nil, err
			}
			if read {
				p.reads.Add(1)
				if p.readHook != nil {
					if err := p.readHook(ctx); err != nil {
						return nil, err
					}
				}
				return []byte(fmt.Sprintf(`{"balance":"%d"}`, args["warehouse"]*2+1)), nil
			}
			p.sums.Add(1)
			if p.hook != nil {
				p.hook(ctx)
			}
			return []byte(fmt.Sprintf(`{"balance":"%d"}`, args["east"]+args["west"])), nil
		},
		ValidateResult: func(context.Context, []byte, []byte) error { return nil }, Recheck: func(context.Context) error { return nil }, OutputFields: func([]byte, []byte) map[string]evidence.SourceField { return output },
	}, nil
}

func (p *stockPlan) start(t *testing.T, east int) *wm.WorkflowInstance {
	t.Helper()
	user := uuid.MustParse(reqctx.GetUserUUID(p.ctx))
	d, err := p.service.CreateDefinition(p.ctx, wf.CreateDefinitionInput{TenantUUID: p.tenant, Name: "stock", CreatedBy: user, Steps: p.steps})
	require.NoError(t, err)
	_, err = p.service.PublishDefinition(p.ctx, wf.PublishDefinitionInput{TenantUUID: p.tenant, DefinitionUUID: d.UUID, PublishedBy: user})
	require.NoError(t, err)
	inst, err := p.service.StartInstance(p.ctx, wf.StartInstanceInput{TenantUUID: p.tenant, DefinitionUUID: d.UUID, Input: map[string]any{"east": east, "west": 4}})
	require.NoError(t, err)
	return inst
}

func (p *stockPlan) run(t *testing.T, inst *wm.WorkflowInstance, n int) (*wm.WorkflowInstance, map[string]wm.WorkflowStepRecord) {
	t.Helper()
	_, err := p.service.DrainDueSteps(context.Background(), wf.DrainDueStepsOptions{InstanceUUID: inst.UUID, LeaseOwner: "worker", MaxIterations: n})
	require.NoError(t, err)
	now, rows, err := p.service.GetInstance(p.ctx, p.tenant, inst.UUID, true)
	require.NoError(t, err)
	records := map[string]wm.WorkflowStepRecord{}
	for _, row := range rows {
		require.NotContains(t, records, row.StepID)
		records[row.StepID] = row
	}
	return now, records
}

func TestT006InventoryJoin(t *testing.T) {
	p := newStockPlan(t)
	inst := p.start(t, 3)
	now, rows := p.run(t, inst, 0)
	require.Equal(t, "succeeded", now.State, now.LastError)
	require.Len(t, rows, 5)
	require.Contains(t, string(now.OutputContext), `"available":"16"`)
	var result struct {
		Sources map[string]evidence.EvidenceReference `json:"sources"`
	}
	require.NoError(t, json.Unmarshal(rows["sum"].PayloadOut, &result))
	require.Len(t, result.Sources, 2)
	require.NotEqual(t, result.Sources["east"], result.Sources["west"])
	require.EqualValues(t, 2, p.reads.Load())
	require.EqualValues(t, 1, p.sums.Load())
	skipped := p.start(t, 6)
	now, rows = p.run(t, skipped, 0)
	require.Equal(t, "succeeded", now.State)
	require.Equal(t, "skipped", rows["sum"].State)
	require.EqualValues(t, 1, p.sums.Load())
}

func TestT006ConcurrentJoin(t *testing.T) {
	p := newStockPlan(t)
	inst := p.start(t, 3)
	p.run(t, inst, 1)
	// Both tools must be in flight before either can return.
	ready := make(chan struct{})
	p.readHook = func(ctx context.Context) error {
		select {
		case <-ready:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := make(chan error, 2)
	for _, name := range []string{"one", "two"} {
		go func(owner string) {
			_, err := p.service.DrainDueSteps(context.Background(), wf.DrainDueStepsOptions{InstanceUUID: inst.UUID, LeaseOwner: owner, BatchSize: 1, MaxIterations: 1})
			done <- err
		}(name)
	}
	require.Eventually(t, func() bool { return p.reads.Load() == 2 }, 2*time.Second, time.Millisecond)
	close(ready)
	for range 2 {
		require.NoError(t, <-done)
	}
	now, rows := p.run(t, inst, 0)
	require.Equal(t, "succeeded", now.State)
	require.Len(t, rows, 5)
	require.EqualValues(t, 1, p.sums.Load())
}

func TestT006TimeoutRetry(t *testing.T) {
	p := newStockPlan(t)
	p.steps[3].Config["skill_plan"].(map[string]any)["timeout_ms"] = 300
	p.hook = func(ctx context.Context) { <-ctx.Done() }
	inst := p.start(t, 3)
	now, rows := p.run(t, inst, 0)
	require.Equal(t, "failed", now.State)
	require.Equal(t, "workflow.skill_plan_timeout", rows["sum"].ErrorCode)
	require.NotContains(t, rows, "end")
	require.EqualValues(t, 1, p.sums.Load())
	retry := wf.ControlInstanceInput{TenantUUID: p.tenant, InstanceUUID: inst.UUID, StepID: "sum", Action: "retry_step", Payload: map[string]any{"east": 123}}
	_, err := p.service.ControlInstance(p.ctx, retry)
	require.Error(t, err)
	retry.Payload = nil
	_, err = p.service.ControlInstance(reqctx.WithUserUUID(p.ctx, uuid.NewString()), retry)
	require.Error(t, err)
	p.hook = nil
	_, err = p.service.ControlInstance(p.ctx, retry)
	require.NoError(t, err)
	_, err = p.service.ControlInstance(p.ctx, retry)
	require.Error(t, err)
	now, rows = p.run(t, inst, 0)
	require.Equal(t, "succeeded", now.State)
	require.EqualValues(t, 1, rows["sum"].Attempt)
	require.EqualValues(t, 2, p.reads.Load())
	require.EqualValues(t, 2, p.sums.Load())
}

func TestT006Cancel(t *testing.T) {
	for _, phase := range []string{"queued", "in_flight"} {
		t.Run(phase, func(t *testing.T) {
			p := newStockPlan(t)
			inst := p.start(t, 3)
			p.run(t, inst, 2)
			control := wf.ControlInstanceInput{TenantUUID: p.tenant, InstanceUUID: inst.UUID, StepID: "sum", Action: "cancel"}
			cancel := func(context.Context) {
				_, err := p.service.ControlInstance(p.ctx, control)
				require.NoError(t, err)
			}
			if phase == "queued" {
				cancel(p.ctx)
			} else {
				p.hook = cancel
			}
			now, rows := p.run(t, inst, 0)
			require.Equal(t, "canceled", now.State)
			require.Equal(t, "canceled", rows["sum"].State)
			require.NotContains(t, rows, "end")
			require.NotContains(t, string(rows["sum"].PayloadOut), "available")
			for _, action := range []string{"retry_step", "resume", "trigger_compensation"} {
				control.Action = action
				_, err := p.service.ControlInstance(p.ctx, control)
				require.Error(t, err)
			}
			if phase == "queued" {
				require.Zero(t, p.sums.Load())
			} else {
				require.EqualValues(t, 1, p.sums.Load())
			}
		})
	}
}

func TestT006PauseAndResume(t *testing.T) {
	p := newStockPlan(t)
	inst := p.start(t, 3)
	p.run(t, inst, 2)
	control := wf.ControlInstanceInput{TenantUUID: p.tenant, InstanceUUID: inst.UUID, Action: "pause"}
	_, err := p.service.ControlInstance(p.ctx, control)
	require.NoError(t, err)
	now, rows := p.run(t, inst, 0)
	require.Equal(t, "suspended", now.State)
	require.Equal(t, "queued", rows["sum"].State)
	require.Zero(t, p.sums.Load())
	control.Action = "resume"
	_, err = p.service.ControlInstance(p.ctx, control)
	require.NoError(t, err)
	now, _ = p.run(t, inst, 0)
	require.Equal(t, "succeeded", now.State)
	require.EqualValues(t, 1, p.sums.Load())
	_, err = p.service.ControlInstance(p.ctx, control)
	require.Error(t, err)
}

func TestT006SourceAndAuthority(t *testing.T) {
	for _, change := range []string{"revoke_upstream", "revoke_target", "swap_receipt", "display_only", "wrong_unit"} {
		t.Run(change, func(t *testing.T) {
			p := newStockPlan(t)
			if change == "wrong_unit" {
				p.steps[1].InputMapping["warehouse"].(map[string]any)["unit"] = "piece"
			}
			inst := p.start(t, 3)
			_, rows := p.run(t, inst, 2)
			switch change {
			case "revoke_upstream", "revoke_target":
				name := "customer.stock"
				if change == "revoke_target" {
					name = "customer.total"
				}
				res := p.db.Model(&agentmodel.AgentSkillBinding{}).Where("agent_id=? AND skill_id=?", p.agent.ID, name).Update("enabled", false)
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
			case "swap_receipt", "display_only":
				data := string(rows["west"].PayloadOut)
				if change == "display_only" {
					data = strings.Replace(string(rows["east"].PayloadOut), `"available":"7"`, `"available":"99"`, 1)
					require.Contains(t, data, `"99"`)
				}
				require.NoError(t, p.db.Model(&wm.WorkflowStepRecord{}).Where("id=?", rows["east"].ID).Update("payload_out", data).Error)
			}
			now, _ := p.run(t, inst, 0)
			if change == "display_only" {
				require.Equal(t, "succeeded", now.State)
				require.Contains(t, string(now.OutputContext), `"available":"16"`)
				return
			}
			require.Equal(t, "failed", now.State)
			require.Zero(t, p.sums.Load())
			if change == "wrong_unit" {
				require.EqualValues(t, 1, p.reads.Load())
			}
		})
	}
}

func TestT006InvalidPlan(t *testing.T) {
	p := newStockPlan(t)
	raw, err := json.Marshal(p.steps)
	require.NoError(t, err)
	for name, mutate := range map[string]func([]wf.StepDefinition){
		"unit":  func(s []wf.StepDefinition) { s[3].InputMapping["east"].(map[string]any)["unit"] = "kg" },
		"scope": func(s []wf.StepDefinition) { s[3].InputMapping["east"].(map[string]any)["scope"] = "orders" },
		"indirect": func(s []wf.StepDefinition) {
			s[3].InputMapping["east"].(map[string]any)["from"] = "{{task.start.output.east}}"
		},
		"unknown_field": func(s []wf.StepDefinition) {
			s[3].InputMapping["east"].(map[string]any)["from"] = "{{task.east.output.hidden}}"
		},
		"extra_metadata": func(s []wf.StepDefinition) { s[3].InputMapping["east"].(map[string]any)["approval"] = true },
		"cycle": func(s []wf.StepDefinition) {
			s[3].NextStepIDs = append(s[3].NextStepIDs, "east")
			s[1].DependsOn = append(s[1].DependsOn, "sum")
		},
		"asymmetric": func(s []wf.StepDefinition) { s[1].NextStepIDs = nil },
		"non_skill":  func(s []wf.StepDefinition) { s[1].NodeKind = "event.emit" },
		"operator": func(s []wf.StepDefinition) {
			s[3].Config["skill_plan"].(map[string]any)["when"].(map[string]any)["op"] = "eval"
		},
		"timeout": func(s []wf.StepDefinition) { s[1].Config["skill_plan"].(map[string]any)["timeout_ms"] = 300001 },
	} {
		t.Run(name, func(t *testing.T) {
			var s []wf.StepDefinition
			require.NoError(t, json.Unmarshal(raw, &s))
			_, err := wf.ValidateStepDefinitions(s)
			require.NoError(t, err)
			mutate(s)
			_, err = wf.ValidateStepDefinitions(s)
			require.Error(t, err)
		})
	}
}
