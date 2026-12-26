package skills

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	evidencesvc "github.com/ArtisanCloud/PowerX/internal/service/agent_evidence"
	wf "github.com/ArtisanCloud/PowerX/internal/service/workflow"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	wm "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func w1Member(t *testing.T, f dependencyFixture) context.Context {
	t.Helper()
	db := f.db
	require.NoError(t, db.AutoMigrate(&iam.User{}, &iam.Member{}, &iam.Role{}, &iam.Permission{}, &iam.RoleBinding{}, &iam.RolePermission{}, &iam.MemberAssignment{}, &agentmodel.AgentAccessGrant{}, &agentmodel.AgentSkillBinding{}))
	// Translate the PostgreSQL types in this private SQLite database only.
	for _, m := range []any{&wm.WorkflowDefinition{}, &wm.WorkflowInstance{}, &wm.WorkflowStepRecord{}, &wm.WorkflowEvent{}} {
		st := &gorm.Statement{DB: db}
		require.NoError(t, st.Parse(m))
		for _, field := range st.Schema.Fields {
			if strings.Contains(field.DefaultValue, "::jsonb") {
				field.DefaultValue = "'{}'"
				field.DefaultValueInterface = nil
			}
			if field.DataType == "timestamp with time zone" {
				field.DataType = "datetime"
			}
		}
		require.NoError(t, db.AutoMigrate(m))
	}
	user := iam.User{}
	user.UUID = uuid.MustParse(reqctx.GetUserUUID(f.ctx))
	require.NoError(t, db.Create(&user).Error)
	member := iam.Member{TenantUUID: f.tenant, UserID: user.ID, UserUUID: user.UUID.String(), Username: "reader"}
	member.UUID = uuid.MustParse(f.member)
	require.NoError(t, db.Create(&member).Error)
	role := iam.Role{TenantUUID: f.tenant, Code: "reader", Name: "Reader"}
	perm := iam.Permission{Module: "com.example.inventory", Resource: "stock", Action: "read"}
	require.NoError(t, db.Create(&role).Error)
	require.NoError(t, db.Create(&perm).Error)
	require.NoError(t, db.Create(&iam.RolePermission{RoleID: role.ID, RoleUUID: role.UUID, PermissionID: perm.ID, PermissionUUID: perm.PermissionUUID}).Error)
	require.NoError(t, db.Create(&iam.RoleBinding{TenantUUID: f.tenant, RoleID: role.ID, RoleUUID: role.UUID.String(), SubjectType: iam.SubMember, SubjectID: member.ID, SubjectUUID: f.member}).Error)
	require.NoError(t, db.Create(&agentmodel.AgentAccessGrant{Env: "dev", TenantUUID: f.tenant, AgentUUID: f.agent.UUID, SubjectType: agentmodel.AgentAccessGrantSubjectMember, SubjectUUID: f.member, Status: "enabled"}).Error)
	ctx := reqctx.WithEnv(reqctx.WithIsRoot(f.ctx, false), "dev")
	ctx = reqctx.WithUserID(reqctx.WithMemberUUID(reqctx.WithMemberID(ctx, member.ID), f.member), user.ID)
	return reqctx.WithTraceID(ctx, uuid.NewString())
}

func w1Inventory(t *testing.T, f dependencyFixture, calls *int, reply *string) *evidence.ToolService {
	field := func(key string) evidence.SourceField {
		return evidence.SourceField{FieldKey: key, LabelKey: key, DatumKind: "quantity", Unit: "1", Scope: "stock", NumericString: true}
	}
	desc := evidence.ToolDescription{AgentUUID: f.agent.UUID.String(), InputFields: map[string]evidence.SourceField{"/warehouse": field("warehouse")}, ResultFields: map[string]evidence.SourceField{"/balance": field("balance")}, Labels: map[string]map[string]string{"en-US": {"warehouse": "Warehouse", "balance": "Balance"}}}
	contract, err := compilePluginSchema(context.Background(), PluginToolSchema{
		Definition: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["balance"],"properties":{"balance":{"type":"string","pattern":"^-?(?:0|[1-9][0-9]*)(?:\\.[0-9]+)?$","maxLength":80}}}`),
		Fields:     map[string]PluginToolField{"/balance": {FieldKey: "balance", LabelKey: "balance", Unit: "1", Scope: "stock"}},
	}, desc.Labels, true)
	require.NoError(t, err)
	return evidence.NewToolService(evidence.ToolServiceOptions{Capability: func(ctx context.Context, id evidence.ToolRunIdentity, tool evidence.ToolDependency) (*evidence.BoundTool, error) {
		require.Equal(t, f.tenant, id.TenantUUID)
		require.Equal(t, f.agent.ID, evidence.ToolAgentID(ctx))
		require.Equal(t, f.member, reqctx.GetMemberUUID(ctx))
		require.False(t, reqctx.IsRoot(ctx))
		require.Equal(t, f.tool.ToolKey, tool.ToolKey)
		return &evidence.BoundTool{Description: desc,
			Binding:       evidence.ToolInvocationBinding{Kind: "capability", RegistrationVersion: 1, AdapterID: "inventory-http", CatalogSHA256: "sha256:" + strings.Repeat("c", 64)},
			Authorization: evidence.ToolAuthorization{DecisionUUID: uuid.NewString(), SubjectUUID: reqctx.GetUserUUID(ctx), Actor: "admin_user"},
			ValidateRequest: func(_ context.Context, raw []byte, inputs []evidence.ResolvedDatum) error {
				require.JSONEq(t, `{"warehouse":3}`, string(raw))
				require.Len(t, inputs, 1)
				return nil
			},
			Invoke: func(context.Context, []byte) ([]byte, error) { (*calls)++; return []byte(*reply), nil },
			ValidateResult: func(_ context.Context, _, raw []byte) error {
				return validatePluginJSON(contract, raw)
			},
			Recheck:      func(context.Context) error { return nil },
			OutputFields: func([]byte, []byte) map[string]evidence.SourceField { return desc.ResultFields },
		}, nil
	}})
}

func TestW1PublishedInventory(t *testing.T) {
	t.Setenv("POWERX_ENV", "dev")
	f := newDependencyFixture(t)
	ctx := w1Member(t, f)
	checks := 0
	f.checks.options.PinnedTools = func(_ context.Context, in DependencyCheckInput, tool ToolDependencyV2, snapshot *repo.ToolCapabilitySnapshot) error {
		require.Equal(t, f.tool, tool)
		require.Equal(t, uint64(1), snapshot.Registration.Version)
		if in.Stage == DependencyExecute {
			checks++
			require.Equal(t, f.agent.ID, in.AgentID)
		}
		return nil
	}
	repository := repo.NewSkillDefinitionRepository(f.db)
	definitions := NewDefinitionService(repository, f.checks)
	source := createAgentAuthoringSource(t, definitions, f.tenant, f.member)
	draft, revision, err := definitions.CreateDraft(ctx, CreateDefinitionDraftInput{TenantUUID: f.tenant, SkillID: "customer.inventory_read", DisplayNameI18n: map[string]string{"en-US": "Inventory"}, DescriptionI18n: map[string]string{"en-US": "Read stock"}, SourceKind: skillmodel.SkillPackageSourceAgentAuthoring, PackageSourceUUID: source.UUID.String(), AuthorMemberUUID: f.member, Definition: f.definition()})
	require.NoError(t, err)
	_, _, err = definitions.PublishCurrentRevision(ctx, PublishDefinitionInput{TenantUUID: f.tenant, DraftUUID: draft.UUID.String(), ArtifactURI: "local://fixture/inventory.tgz", Checksum: "sha256:fixture", UpdatedByMemberUUID: f.member})
	require.NoError(t, err)
	require.NoError(t, definitions.CheckRunnableForAgent(ctx, f.tenant, draft.SkillID, "dev", f.agent.ID))
	binding := agentmodel.AgentSkillBinding{Env: "dev", TenantUUID: &f.tenant, AgentID: f.agent.ID, SkillID: draft.SkillID, Enabled: true}
	require.NoError(t, f.db.Create(&binding).Error)
	store := evidencesvc.NewService(f.db)
	calls := 0
	reply := `{"balance":"7"}`
	runtime := NewDefinitionInvokeService(repository, NewManifestExecutor(ManifestExecutorOptions{Dependencies: f.checks, EvidenceStore: store, Tools: w1Inventory(t, f, &calls, &reply)}), nil)
	payload := map[string]any{"warehouse": 3}
	direct, err := evidence.WithDirectToolInput(ctx, payload)
	require.NoError(t, err)
	request := InvokeRequest{TenantUUID: f.tenant, SkillID: draft.SkillID, Version: revision.UUID.String(), TraceID: uuid.NewString(), InvokePath: "agent.skill_task", Entrypoint: "runbook.default"}
	invokeAgent := func() (*InvokeExecutionResult, error) {
		return runtime.Execute(direct, request, payload, map[string]any{"agent_id": f.agent.ID})
	}
	result, err := invokeAgent()
	require.NoError(t, err)
	a, err := store.Read(ctx, result.Result["response_evidence"].(evidence.EvidenceReference))
	require.NoError(t, err)

	invoker := NewWorkflowSkillInvoker(f.db, runtime)
	svc := wf.NewService(f.db, wf.ServiceOptions{SkillInvoker: invoker})
	user := uuid.MustParse(reqctx.GetUserUUID(ctx))
	step := wf.StepDefinition{ID: "read", Type: "system", NodeKind: "skill.invoke", DependsOn: []string{"capture"}, NextStepIDs: []string{"end"}, Config: map[string]any{"skill_id": draft.SkillID, "skill_version": revision.UUID.String(), "agent_uuid": f.agent.UUID.String(), "entrypoint": "runbook.default", "input_path": "$.in", "output_path": "$.out", "is_root": true}}
	steps := []wf.StepDefinition{
		{ID: "capture", Type: "system", NodeKind: "input.capture", Config: map[string]any{"input_schema_ref": "stock", "source_policy": map[string]any{"structured": true}, "artifact_output_path": "$.in"}, NextStepIDs: []string{"read"}},
		step, {ID: "end", Type: "system", NodeKind: "workflow.end", DependsOn: []string{"read"}}}
	// A portable template can be saved but cannot be published unbound.
	unbound := append([]wf.StepDefinition(nil), steps...)
	unbound[1].Config = map[string]any{"skill_id": draft.SkillID, "entrypoint": "runbook.default", "input_path": "$.in", "output_path": "$.out"}
	template, err := svc.CreateDefinition(ctx, wf.CreateDefinitionInput{TenantUUID: f.tenant, Name: "template", CreatedBy: user, Steps: unbound})
	require.NoError(t, err)
	_, err = svc.PublishDefinition(ctx, wf.PublishDefinitionInput{TenantUUID: f.tenant, DefinitionUUID: template.UUID, PublishedBy: user})
	require.ErrorContains(t, err, "workflow.skill_agent_required")
	def, err := svc.CreateDefinition(ctx, wf.CreateDefinitionInput{TenantUUID: f.tenant, Name: "inventory", CreatedBy: user, Steps: steps})
	require.NoError(t, err)
	_, err = svc.PublishDefinition(ctx, wf.PublishDefinitionInput{TenantUUID: f.tenant, DefinitionUUID: def.UUID, PublishedBy: user})
	require.NoError(t, err)
	instance, err := svc.StartInstance(ctx, wf.StartInstanceInput{TenantUUID: f.tenant, DefinitionUUID: def.UUID, Input: payload})
	require.NoError(t, err)
	worker := reqctx.WithIsRoot(context.Background(), true)
	_, err = svc.DrainDueSteps(worker, wf.DrainDueStepsOptions{InstanceUUID: instance.UUID, LeaseOwner: "test"})
	require.NoError(t, err)
	saved, records, err := svc.GetInstance(ctx, f.tenant, instance.UUID, true)
	require.NoError(t, err)
	require.Equal(t, "succeeded", saved.State, saved.LastError)
	require.Len(t, records, 3)
	var out struct {
		Ref evidence.EvidenceReference `json:"response_evidence"`
	}
	for _, record := range records {
		if record.StepID == "read" {
			require.NoError(t, json.Unmarshal(record.PayloadOut, &out))
		}
	}
	b, err := store.Read(ctx, out.Ref)
	require.NoError(t, err)
	for _, archive := range []evidence.RunEvidenceArchive{a, b} {
		require.Equal(t, f.agent.UUID.String(), archive.AgentUUID)
		require.Equal(t, f.tenant, archive.TenantUUID)
		require.Equal(t, revision.UUID.String(), archive.RevisionUUID)
		require.Len(t, archive.Receipts, 1)
		require.Equal(t, user.String(), archive.Receipts[0].Authorization.SubjectUUID)
		require.Equal(t, "7", archive.Report.Presentation.Computed[0].Value)
	}
	require.Equal(t, saved.TraceID, b.TraceID)
	require.NotEqual(t, a.RunID, b.RunID)
	require.NotEqual(t, a.Receipts[0].ExecutionUUID, b.Receipts[0].ExecutionUUID)
	require.Equal(t, a.Receipts[0].Request.SHA256, b.Receipts[0].Request.SHA256)
	require.Equal(t, a.Receipts[0].Tool, b.Receipts[0].Tool)
	require.Equal(t, 2, checks)
	require.Equal(t, 2, calls)
	t.Logf("W1 tool=%s version=%s input=%s calls=%d", f.tool.ToolKey, f.tool.Version, b.Receipts[0].Request.SHA256, calls)
	exec := wf.NodeExecutionContext{Instance: saved, TenantUUID: f.tenant, TraceID: saved.TraceID, Step: step, Payload: payload}
	retry := func() error { _, err := wf.NewSkillAdapter(invoker).Execute(worker, exec); return err }
	_, err = wf.NewSkillAdapter(NewWorkflowSkillInvoker(f.db, nil)).Execute(worker, exec)
	require.ErrorIs(t, err, wf.ErrSkillInvokerUnavailable)
	step.Config["skill_version"] = uuid.NewString()
	require.ErrorContains(t, retry(), "skill.definition_revision_not_current")
	step.Config["skill_version"] = revision.UUID.String()
	exec.Payload = map[string]any{"warehouse": 4}
	require.ErrorContains(t, retry(), "evidence.source_invalid")
	exec.Payload = map[string]any{"warehouse": "3"}
	require.ErrorContains(t, retry(), "evidence.source_invalid")
	exec.Payload = payload
	require.Equal(t, 2, calls)
	reply = `{"balance":7}`
	require.ErrorContains(t, retry(), "evidence.tool_result_invalid")
	require.Equal(t, 3, calls)
	reply = `{"balance":"7"}`
	require.NoError(t, f.db.Model(&agentmodel.AgentAccessGrant{}).Where("agent_uuid=?", f.agent.UUID).Update("status", "disabled").Error)
	require.ErrorIs(t, retry(), errWorkflowDenied)
	require.NoError(t, f.db.Model(&agentmodel.AgentAccessGrant{}).Where("agent_uuid=?", f.agent.UUID).Update("status", "enabled").Error)
	require.NoError(t, f.db.Model(&binding).Update("enabled", false).Error)
	require.ErrorIs(t, retry(), errWorkflowDenied)
	require.NoError(t, f.db.Model(&binding).Update("enabled", true).Error)
	require.NoError(t, f.db.Model(&iam.Member{}).Where("uuid=?", f.member).Update("status", 0).Error)
	require.ErrorIs(t, retry(), errWorkflowDenied)
	require.NoError(t, f.db.Model(&iam.Member{}).Where("uuid=?", f.member).Update("status", 1).Error)
	require.NoError(t, f.db.Model(&agentmodel.AgentCapabilityGrant{}).Where("agent_uuid=?", f.agent.UUID).Update("status", "disabled").Error)
	require.ErrorContains(t, retry(), "skill.tool_dependency_denied")
	_, err = invokeAgent()
	require.ErrorContains(t, err, "skill.tool_dependency_denied")
	_, err = store.Read(ctx, out.Ref)
	require.ErrorContains(t, err, "evidence.snapshot_unavailable")
	require.NoError(t, f.db.Model(&agentmodel.AgentCapabilityGrant{}).Where("agent_uuid=?", f.agent.UUID).Update("status", "enabled").Error)
	_, err = store.Read(ctx, out.Ref)
	require.NoError(t, err)

	// Simulate an imported, already published routed definition. Even supplying
	// its route ID in the node cannot authorize the ordinary Skill entry point.
	for _, key := range []string{spu.Skill, spu.ListSkill} {
		profile, ok := spu.ForSkill(key, spu.ListVersion)
		require.True(t, ok)
		raw, err := json.Marshal(spu.Definition(profile.Tool(uuid.NewString(), uuid.NewString(), "sha256:"+strings.Repeat("a", 64))))
		require.NoError(t, err)
		require.NoError(t, f.db.Model(draft).Update("skill_id", key).Error)
		require.NoError(t, f.db.Model(revision).Updates(map[string]any{"definition_json": string(raw), "published_checksum": profile.Checksum()}).Error)
		require.NoError(t, f.db.Model(&binding).Update("skill_id", key).Error)
		step.Config["skill_id"], step.Config["route_id"] = key, profile.Route
		require.ErrorContains(t, retry(), "skill.tool_dependency_denied")
	}
	require.Equal(t, 3, calls, "denied attempts must not invoke the tool")
}
