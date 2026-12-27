package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	trace "github.com/ArtisanCloud/PowerX/internal/service/agent_trace"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/event_bus"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	routeFixturePackage = `{"api_version":"powerx.routing/v1","namespace":"org.example.lab","revision":1,
		"categories":[{"id":"org.example.lab.track","name":"跟踪","extends":"fact_query"}],
		"routes":[{"id":"org.example.lab.query","category":"org.example.lab.track","description":"进度",
			"examples":["进度怎样"],"actions":["org.example.lab.check"],"target":{"type":"capability","id":"org.example.lab.status"},
			"policy":{"effect":"read","risk":"low","confirmation":false,"approval":false}},
			{"id":"org.example.lab.request","category":"business_action","description":"申请","examples":["申请"],
			 "actions":["org.example.lab.apply"],"target":{"type":"capability","id":"org.example.lab.submit"},
			 "policy":{"effect":"write","risk":"high","confirmation":false,"approval":true}},
			{"id":"org.example.lab.review","category":"business_action","description":"判断申请","examples":["判断"],
			 "resolver":{"capability_id":"org.example.lab.decide","choices":{"submit":{"type":"capability","id":"org.example.lab.submit"},"status":{"type":"capability","id":"org.example.lab.status"}}},
			 "policy":{"effect":"none","risk":"low","confirmation":false,"approval":false}},
			{"id":"org.example.lab.confirm","category":"business_action","description":"用户确认申请","examples":["确认提交"],
			 "target":{"type":"capability","id":"org.example.lab.submit"},
			 "policy":{"effect":"write","risk":"high","confirmation":true,"approval":true}}]}`
	queryProposal  = `{"routes":["org.example.lab.query"],"inputs":{"code":"PRIVATE-123"}}`
	writeProposal  = `{"routes":["org.example.lab.request"],"inputs":{"code":"PRIVATE-123"}}`
	reviewProposal = `{"routes":["org.example.lab.review"],"inputs":{"code":"PRIVATE-123"}}`
)

type routingFixture struct {
	db                                   *gorm.DB
	run                                  routing.Run
	engine                               *Engine
	snapshot                             *ResourceSnapshot
	router                               *routing.Router
	obj                                  uuid.UUID
	source                               routing.Source
	grants                               map[string]routing.Resource
	grantAgent, objectTenant             uuid.UUID
	denied                               atomic.Bool
	reads, writes, selections, decisions atomic.Int32
}

func (f *routingFixture) Authorize(ctx context.Context, _ *gorm.DB, s routing.Scope, source routing.Source, op routing.Operation) (string, error) {
	if s != f.run.Scope || source != f.source || (op != routing.Use && !reqctx.IsRoot(ctx)) {
		return "", routing.ErrDenied
	}
	return routing.Subject(ctx), nil
}

func (f *routingFixture) Resolve(_ context.Context, _ *gorm.DB, s routing.Scope, src routing.Source, target r.Target, version string) (routing.Resource, error) {
	v, ok := f.grants[target.ID]
	if !ok || target != v.Target || s.Agent != f.grantAgent || s != f.run.Scope || src != f.source || (version != "" && version != v.Binding.Version) || f.denied.Load() {
		return routing.Resource{}, routing.ErrDenied
	}
	return v, nil
}

func (f *routingFixture) Inspect(_ context.Context, run routing.Run, _ routing.Resource, inputs map[string]any) (routing.Object, error) {
	if inputs["code"] != "PRIVATE-123" || run.Subject != f.run.Subject {
		return routing.Object{}, routing.ErrDenied
	}
	return routing.Object{Tenant: f.objectTenant, ID: f.obj, Version: "v1", Minimum: r.Policy{Effect: "none", Risk: "low"}}, nil
}
func (f *routingFixture) Invoke(_ context.Context, c routing.Call) (routing.Receipt, error) {
	switch c.Resource.Target.ID {
	case "org.example.lab.status":
		f.reads.Add(1)
	case "org.example.lab.submit":
		f.writes.Add(1)
	default:
		return routing.Receipt{}, routing.ErrDenied
	}
	condition := true
	return routing.Receipt{Operation: c.Operation, Ref: uuid.New(), Tenant: c.Run.Tenant, Object: f.obj, Value: "ok", Condition: &condition}, nil
}
func (f *routingFixture) Reconcile(context.Context, routing.Call) (routing.Receipt, error) {
	return routing.Receipt{}, routing.ErrDenied
}
func (f *routingFixture) Read(_ context.Context, _ routing.Call) ([]byte, error) {
	f.decisions.Add(1)
	return json.Marshal(r.ResolverResult{Choice: "submit", ReasonCode: "needs_review", EvidenceRef: uuid.NewString()})
}
func (f *routingFixture) Evidence(context.Context, routing.Run, routing.Resource, uuid.UUID) (r.Evidence, error) {
	// An uncorroborated provider response can never authorize the target.
	return r.Evidence{}, routing.ErrDenied
}

func (f *routingFixture) context(ctx context.Context) context.Context {
	ctx = reqctx.WithUserUUID(reqctx.WithEnv(reqctx.WithTenantUUID(ctx, f.run.Tenant.String()), f.run.Env), f.run.Subject)
	for k, v := range map[string]string{"env": f.run.Env, "tenant_uuid": f.run.Tenant.String(), "runtime_run_uuid": f.run.ID.String(), "runtime_snapshot_uuid": f.run.Snapshot.String(),
		"session_uuid": f.run.Session.String(), "message_uuid": f.run.Message.String(), "session_id": "17", "message_id": "23", "agent_id": "9", "agent_uuid": f.run.Agent.String()} {
		ctx = context.WithValue(ctx, k, v)
	}
	return ContextWithResourceSnapshot(ctx, f.snapshot)
}

func routeRuntime(t *testing.T, proposals ...string) (*routingFixture, context.Context) {
	t.Helper()
	schema := coremodel.PowerXSchema
	coremodel.PowerXSchema = "main"
	t.Cleanup(func() { coremodel.PowerXSchema = schema })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	raw.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = raw.Close() })
	require.NoError(t, db.AutoMigrate(&m.RoutingRevision{}, &m.RoutingBinding{}, &m.RoutingOverride{},
		&m.RoutingPlan{}, &m.RoutingTask{}, &m.RoutingOperation{}, &m.RoutingEvent{}, &dbmodel.AgentCapabilityApproval{}))
	f := &routingFixture{db: db, engine: &Engine{mgr: agent.NewAgentManager()}, obj: uuid.New(), source: routing.Source{Kind: "plugin", Namespace: "org.example.lab", ID: uuid.New()},
		run:    routing.Run{Scope: routing.Scope{Tenant: uuid.New(), Agent: uuid.New(), Env: "dev"}, ID: uuid.New(), Session: uuid.New(), Message: uuid.New(), Subject: uuid.NewString()},
		grants: map[string]routing.Resource{}}
	f.snapshot, err = NewResourceSnapshot(f.run.Tenant.String(), f.run.Agent, nil, time.Now())
	require.NoError(t, err)
	f.snapshot.ExpiresAt = time.Now().Add(10 * time.Minute)
	ctx := f.context(context.Background())
	f.run, _ = businessRun(ctx)
	f.grantAgent, f.objectTenant = f.run.Agent, f.run.Tenant
	for _, key := range []string{"status", "submit", "decide"} {
		id := f.source.Namespace + "." + key
		policy := r.Policy{Effect: "read", Risk: "low"}
		if key == "submit" {
			policy = r.Policy{Effect: "write", Risk: "high", Approval: true}
		}
		f.grants[id] = routing.Resource{UUID: uuid.New(), Target: r.Target{ID: id, Type: "capability"},
			Binding: r.Binding{Version: "1.0", Policy: policy, CanResolve: key == "decide"}, RequiresObject: true,
			PublicValues: map[string]string{"ok": "已核验"}, Fields: map[string]routing.Field{"code": {Type: "string", Required: true}}}
	}
	registry, err := routing.NewRegistry(db, f, nil)
	require.NoError(t, err)
	f.router, err = routing.NewRouter(registry, f, routing.Options{Approvals: BusinessApprovals{}, Resolver: f, MaxResolvers: 2, ResolverTimeout: time.Second, MaxGoals: 8})
	require.NoError(t, err)
	_, err = registry.Publish(reqctx.WithIsRoot(ctx, true), f.run.Scope, f.source, 0, []byte(routeFixturePackage))
	require.NoError(t, err)
	f.engine.mgr.SetBusinessRouting(f.router, func(context.Context, string, []routing.Candidate) ([]byte, error) {
		f.selections.Add(1)
		return []byte(`{"goals":[` + strings.Join(proposals, ",") + `]}`), nil
	})
	return f, ctx
}

func TestBusinessRuntimeServiceCannotImpersonateUser(t *testing.T) {
	for _, proposal := range []string{writeProposal, strings.Replace(writeProposal, ".request", ".confirm", 1)} {
		f, _ := routeRuntime(t, proposal)
		ctx := reqctx.WithEnv(reqctx.WithTenantUUID(context.Background(), f.run.Tenant.String()), f.run.Env)
		ctx = context.WithValue(ctx, "session_id", f.run.Session.String())
		ctx = context.WithValue(ctx, "message_id", f.run.Message.String())
		ctx = context.WithValue(ctx, "agent_id", f.run.Agent.String())
		ctx = routing.WithServicePrincipal(ctx, routing.ServicePrincipal{Plugin: f.source.Namespace, Actor: "client:test-service"})
		ctx = withBusinessAdmission(ctx, f.run.ID, f.run.Agent, f.run.Session, f.run.Message, f.run.Deadline)
		f.run, _ = businessRun(ctx)
		result, plan, err := f.engine.RunPlanInvoke(ctx, "PRIVATE-123", nil, "", &captureSink{})
		require.NoError(t, err)
		require.Equal(t, "blocked", result.Metadata["outcome"])
		id := uuid.MustParse(strings.TrimPrefix(plan.PlanID, routePlanPrefix))
		states, err := f.router.Current(ctx, f.run, id)
		require.NoError(t, err)
		require.Equal(t, "routing.user_required", states[0].Reason)
		var count int64
		require.NoError(t, f.db.Model(&dbmodel.AgentCapabilityApproval{}).Count(&count).Error)
		require.Zero(t, count)
		require.Zero(t, f.writes.Load())
	}
}

func TestBusinessRuntimeApprovalResumeAndRedactedHistory(t *testing.T) {
	f, ctx := routeRuntime(t, queryProposal, writeProposal)
	store := &fakeSkillStateStore{}
	ctx = ContextWithSkillStateStore(ctx, store)
	sink := &captureSink{}
	result, plan, err := f.engine.RunPlanInvoke(ctx, "PRIVATE-123", nil, "", sink)
	require.NoError(t, err)
	require.Equal(t, "partial", result.Metadata["outcome"])
	require.EqualValues(t, 1, f.reads.Load())
	require.Zero(t, f.writes.Load())
	require.Contains(t, store.got.State["missing"], "approval_evidence")
	id := uuid.MustParse(strings.TrimPrefix(plan.PlanID, routePlanPrefix))
	history, err := f.router.History(ctx, f.run, id, 0)
	require.NoError(t, err)
	var stream []routing.Event
	for i, event := range sink.events {
		if event == dto.EventNodeEnd {
			stream = append(stream, sink.data[i].(map[string]any)["result"].(routing.Event))
		}
	}
	require.Equal(t, history, stream)
	data, err := json.Marshal(sink.data)
	require.NoError(t, err)
	for _, private := range []string{"PRIVATE-123", f.obj.String(), f.run.Subject, "org.example.lab.submit", "approval_uuid"} {
		require.NotContains(t, string(data), private)
	}
	var approval dbmodel.AgentCapabilityApproval
	require.NoError(t, f.db.Take(&approval).Error)
	svc := NewCapabilityApprovalService(f.db)
	scope := businessApprovalScope(f.run)
	require.Error(t, svc.Approve(ctx, scope, approval.UUID, f.run.Subject))
	require.NoError(t, svc.Approve(ctx, scope, approval.UUID, uuid.NewString()))
	load := func() (*ApprovedCapabilityResume, error) {
		return svc.LoadApprovedForResume(ctx, f.run.Env, f.run.Tenant.String(), f.run.Subject, f.run.Agent, f.run.Session, approval.UUID)
	}
	resume, err := load()
	require.NoError(t, err)
	ctx, err = ContextWithCapabilityApprovals(ctx, []CapabilityApproval{resume.Approval})
	require.NoError(t, err)
	ctx = context.WithValue(ctx, "runtime_approved_resume", true)
	schedule, ok, err := f.engine.BusinessApprovalPlan(ctx, resume)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, *plan, schedule)
	bad := schedule
	bad.Tasks = append([]flowschema.PlanTask(nil), schedule.Tasks...)
	bad.Tasks[1].Params = map[string]any{"approved": true}
	require.Error(t, f.engine.RunApprovedResume(ctx, bad, &captureSink{}))
	require.Zero(t, f.writes.Load())
	resumed := &captureSink{}
	require.NoError(t, f.engine.RunApprovedResume(ctx, schedule, resumed))
	require.EqualValues(t, 1, f.writes.Load())
	require.EqualValues(t, 1, f.selections.Load())
	require.EqualValues(t, 1, f.reads.Load())
	_, err = load()
	require.Error(t, err)
	again, err := f.router.History(ctx, f.run, id, history[len(history)-1].Cursor)
	require.NoError(t, err)
	require.NotEmpty(t, again)
	require.Equal(t, "completed", again[len(again)-1].Status)
	require.EqualValues(t, 1, f.writes.Load())
	var resumedEvents []routing.Event
	for i, name := range resumed.events {
		if name == dto.EventNodeEnd {
			resumedEvents = append(resumedEvents, resumed.data[i].(map[string]any)["result"].(routing.Event))
		}
	}
	require.Equal(t, again, resumedEvents)
}

func TestBusinessRuntimeActionAndUntrustedControl(t *testing.T) {
	f, ctx := routeRuntime(t)
	_, err := ContextWithBusinessAction(ctx, []byte(`{"action":"org.example.lab.check","inputs":{},"approved":true}`))
	require.Error(t, err)
	ctx, err = ContextWithBusinessAction(ctx, []byte(`{"action":"org.example.lab.check","inputs":{"code":"PRIVATE-123"}}`))
	require.NoError(t, err)
	require.ErrorIs(t, f.engine.Run(ctx, "unused", nil, "arbitrary.flow", &captureSink{}), routing.ErrDenied)
	require.NoError(t, f.engine.Run(ctx, "unused", nil, "", &captureSink{}))
	require.Zero(t, f.selections.Load())
	require.EqualValues(t, 1, f.reads.Load())
	require.Zero(t, f.writes.Load())
}

// Exercise the production planner, stream delivery, guarded invoker, result
// objects, event cursor and verified final read. Only Redis and the Host are fakes.
func (f *routingFixture) worker(t *testing.T, afterPlan func(), expected []string, outcome string, inspect ...func(*agent_run.RedisStore, businessReplyView)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store, err := agent_run.NewRedisStore(client)
	require.NoError(t, err)
	queue, err := event_bus.NewRedisStreamTaskDriver(client, time.Minute)
	require.NoError(t, err)
	id := agent_run.Snapshot{TenantUUID: f.run.Tenant.String(), Env: f.run.Env, RunID: f.run.ID.String(), SessionID: f.run.Session.String(), MessageID: f.run.Message.String(), TraceID: uuid.NewString(), Status: "accepted", DeadlineAt: time.Now().Add(time.Minute)}
	_, err = store.Create(ctx, id)
	require.NoError(t, err)
	run, err := store.StartPlanning(ctx, id)
	require.NoError(t, err)
	_, run, err = store.LeaseTask(ctx, id, run.Version, 0, "plan", "planner", 1, time.Now().Add(time.Minute))
	require.NoError(t, err)
	_, run, err = store.StartTask(ctx, id, run.Version, 0, "plan", "planner", 1)
	require.NoError(t, err)
	objects := &planMemoryObjects{items: map[string][]byte{}}
	ref := agent_run.TaskRef{TenantUUID: id.TenantUUID, Env: id.Env, RunID: id.RunID, TaskID: "plan", Attempt: 1}
	loader := planningInputLoaderFunc(func(callCtx context.Context, _ agent_run.TaskRef) (InvokePlanningInput, error) {
		return InvokePlanningInput{Context: f.context(callCtx), Message: "PRIVATE-123"}, nil
	})
	builder := &ServiceSessionPlanBuilder{Loader: loader, Engine: f.engine, Objects: objects, Pool: func(flowschema.PlanTask) (string, error) { return "analysis", nil }}
	planned, err := builder.Build(ctx, ref, "agent:"+id.RunID+":plan:1")
	require.NoError(t, err)
	require.Len(t, planned.Plan.Tasks, len(expected)+1)
	_, err = store.CompletePlanning(ctx, id, run.Version, "planner", 1, planned.Plan, planned.ResultRef, planned.EvidenceRef)
	require.NoError(t, err)
	if afterPlan != nil {
		afterPlan()
	}
	_, err = store.ReconcilePlan(ctx, id)
	require.NoError(t, err)
	_, err = store.DispatchPending(ctx, id, queue, 100)
	require.NoError(t, err)
	executor := &ServiceSessionTaskExecutor{Runs: store, Objects: objects, Invoker: &ManagerTaskInvoker{Manager: f.engine.mgr}, Loader: loader}
	for i := 0; i <= len(expected)+1; i++ {
		deliveries, err := queue.Dequeue(ctx, id.TenantUUID+":"+id.Env, agent_run.AgentTaskSubscriber, "workers", "worker", 10, time.Millisecond)
		require.NoError(t, err)
		require.NotEmpty(t, deliveries)
		for _, d := range deliveries {
			if d.Message.ID == id.RunID+":0:plan:1" {
				require.NoError(t, queue.Ack(ctx, d))
				continue
			}
			require.NoError(t, store.ProcessDelivery(ctx, queue, d, executor))
		}
		run, err = store.Get(ctx, id.TenantUUID, id.Env, id.RunID)
		require.NoError(t, err)
		if run.Status == "completed" {
			break
		}
	}
	require.Equal(t, "completed", run.Status)
	events, err := store.Events(ctx, id.TenantUUID, id.Env, id.RunID, 0, 100)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	cursor := events[len(events)/2].Seq
	tail, err := store.Events(ctx, id.TenantUUID, id.Env, id.RunID, cursor, 100)
	require.NoError(t, err)
	require.Equal(t, events[len(events)/2+1:], tail)
	for i, code := range append(expected, "reply."+outcome) {
		step := planned.Plan.Tasks[i].TaskID
		task, err := store.GetTask(ctx, id, 1, step)
		require.NoError(t, err)
		require.Equal(t, "routing."+code, task.ReasonCode)
		found := false
		for _, evt := range events {
			if evt.TaskID == step && evt.ReasonCode == task.ReasonCode {
				found = true
			}
		}
		require.True(t, found, "missing %s in %v", code, events)
	}
	reader := &DurableFinalOutputReader{Runs: store, Objects: objects}
	final, err := reader.ReadFinalOutput(ctx, run)
	require.NoError(t, err)
	var report map[string]any
	require.NoError(t, json.Unmarshal(final.ResponseEnvelope, &report))
	_, err = evidence.ValidateReport(report)
	require.NoError(t, err)
	var reply businessReplyView
	require.NoError(t, json.Unmarshal(final.BusinessReply, &reply))
	require.Equal(t, r.BusinessReplySchema, reply.Schema)
	require.Equal(t, outcome, reply.Outcome)
	require.Equal(t, report["source_digest"], reply.SourceDigest)
	require.Len(t, reply.Items, len(expected))
	for _, read := range inspect {
		read(store, reply)
	}
	require.NotEmpty(t, final.Content)
	require.NotContains(t, final.Content, "已核验完成")
	for _, private := range []string{"PRIVATE-123", f.obj.String(), f.run.Subject, "org.example.lab.submit", "approval_uuid"} {
		require.NotContains(t, string(final.ResponseEnvelope), private)
		require.NotContains(t, string(final.BusinessReply)+final.Content, private)
	}
}

func TestBusinessRuntimeWorkerHistory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		goals   []string
		status  []string
		outcome string
		reads   int32
	}{
		{"success", []string{queryProposal}, []string{"goal.completed"}, "completed", 1},
		{"partial", []string{queryProposal, writeProposal}, []string{"goal.completed", "goal.awaiting_approval"}, "partial", 1},
		{"duplicate", []string{queryProposal, queryProposal}, []string{"goal.completed", "goal.skipped"}, "partial", 1},
		{"approval", []string{writeProposal}, []string{"goal.awaiting_approval"}, "awaiting_approval", 0},
		{"forged_resolver", []string{reviewProposal}, []string{"goal.blocked"}, "blocked", 0},
		{"waiting", []string{writeProposal, strings.TrimSuffix(queryProposal, "}") + `,"depends_on":[0]}`}, []string{"goal.awaiting_approval", "goal.waiting"}, "awaiting_approval", 0},
		{"revoked", []string{writeProposal}, []string{"goal.denied"}, "blocked", 0},
		{"conditional", []string{queryProposal, strings.TrimSuffix(writeProposal, "}") + `,"depends_on":[0],"when":"if_false"}`}, []string{"goal.completed", "goal.skipped"}, "completed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := routeRuntime(t, tc.goals...)
			f.worker(t, func() { f.denied.Store(tc.name == "revoked") }, tc.status, tc.outcome)
			require.Equal(t, tc.reads, f.reads.Load())
			require.Zero(t, f.writes.Load())
			require.EqualValues(t, 1, f.selections.Load())
			if tc.name == "forged_resolver" {
				require.EqualValues(t, 1, f.decisions.Load())
			}
		})
	}
}

func TestBusinessRuntimeFrozenActionAdmission(t *testing.T) {
	svc, db, original, cfg := adminRunFixture(t)
	ctx, err := ContextWithBusinessAction(original, []byte(`{"action":"org.example.lab.check","inputs":{"code":"PRIVATE-123"}}`))
	require.NoError(t, err)
	first, err := svc.Admit(ctx, "review", cfg, "", "request-key")
	require.NoError(t, err)
	again, err := svc.Admit(ctx, "review", cfg, "", "request-key")
	require.NoError(t, err)
	require.Equal(t, first.RunID, again.RunID)
	var row m.AdminRunAdmission
	require.NoError(t, db.First(&row).Error)
	frozen, err := loadAdminRunInput(ctx, svc.Objects, &row)
	require.NoError(t, err)
	require.Equal(t, "powerx.agent.admin-input/v2", frozen.Schema)
	require.Equal(t, "org.example.lab.check", frozen.Action.ID)
	require.Empty(t, frozen.Config.APIKey)
	forged, err := ContextWithBusinessAction(original, []byte(`{"action":"org.example.lab.apply","inputs":{"code":"PRIVATE-123"}}`))
	require.NoError(t, err)
	for _, wrong := range []context.Context{original, forged} {
		_, err = svc.Admit(wrong, "review", cfg, "", "request-key")
		require.ErrorIs(t, err, agent_run.ErrConflict)
	}
}

func TestBusinessRuntimeRefusalAndPendingAreValidReplies(t *testing.T) {
	for _, role := range []struct{ request, want string }{
		{reviewProposal, "当前无法执行此操作"},
		{writeProposal, "等待独立审批"},
		{`{"routes":["org.example.lab.query"],"inputs":{}}`, "请补充所需信息"},
	} {
		f, ctx := routeRuntime(t, role.request)
		sink := &serviceSessionFinalSink{}
		err := f.engine.Run(ctx, "PRIVATE-123", nil, "", sink)
		require.NoError(t, err)
		content, err := sink.result()
		require.NoError(t, err)
		require.Contains(t, content, role.want)
		require.NotContains(t, content, "PRIVATE-123")
		require.Zero(t, f.writes.Load())
	}
	invalid := &serviceSessionFinalSink{}
	require.Error(t, invalid.Emit(dto.EventFinal, map[string]any{"success": false, "data": map[string]any{"content": "fake"}, "metadata": map[string]any{"durable_response_verified": true}}))
}

func TestBusinessRuntimeSyncAndWorkerDenials(t *testing.T) {
	for _, tc := range []struct{ name, request, status, reason string }{
		{"same_plugin_other_agent", writeProposal, "blocked", "routing.unavailable"},
		{"cross_tenant_object", writeProposal, "blocked", "routing.object_denied"},
		{"no_approval", writeProposal, "awaiting_approval", "routing.approval_required"},
		{"revoked_after_plan", writeProposal, "denied", "routing.revoked"},
		{"forged_proof", reviewProposal, "blocked", "routing.resolver_invalid"},
	} {
		for _, path := range []string{"sync", "worker"} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				f, ctx := routeRuntime(t, tc.request)
				switch tc.name {
				case "same_plugin_other_agent":
					f.grantAgent = uuid.New()
				case "cross_tenant_object":
					f.objectTenant = uuid.New()
				}
				revoke := func() { f.denied.Store(tc.name == "revoked_after_plan") }
				if path == "worker" {
					reply := "blocked"
					if tc.name == "no_approval" {
						reply = "awaiting_approval"
					}
					f.worker(t, revoke, []string{"goal." + tc.status}, reply)
				} else {
					if tc.name == "revoked_after_plan" {
						_, err := f.engine.BuildInvokePlan(ctx, "PRIVATE-123", nil, "")
						require.NoError(t, err)
						revoke()
					}
					require.NoError(t, f.engine.Run(ctx, "PRIVATE-123", nil, "", &captureSink{}))
				}
				var task m.RoutingTask
				require.NoError(t, f.db.Take(&task).Error)
				require.Equal(t, tc.status, task.Status)
				require.Equal(t, tc.reason, task.ReasonCode)
				require.Zero(t, f.writes.Load())
				require.Zero(t, f.reads.Load())
				if tc.name == "same_plugin_other_agent" {
					require.Zero(t, f.selections.Load(), "no ungranted candidate can reach the model")
				}
				t.Logf("reason=%s reads=%d writes=%d", task.ReasonCode, f.reads.Load(), f.writes.Load())
			})
		}
	}
}

func TestBusinessRuntimeMissingAdmissionCannotBypassBinding(t *testing.T) {
	f, ctx := routeRuntime(t, writeProposal)
	without := reqctx.WithTenantUUID(reqctx.WithEnv(context.Background(), f.run.Env), f.run.Tenant.String())
	without = context.WithValue(without, "agent_uuid", f.run.Agent.String())
	for _, invalid := range []context.Context{without, reqctx.WithTenantUUID(ctx, uuid.NewString())} {
		_, err := f.engine.planBusiness(invalid, "PRIVATE-123", "")
		require.ErrorIs(t, err, routing.ErrDenied)
	}
	unbound := context.WithValue(without, "agent_uuid", uuid.NewString())
	plan, err := f.engine.planBusiness(unbound, "legacy", "flow")
	require.NoError(t, err)
	require.Nil(t, plan)
	require.Zero(t, f.writes.Load())
}

func TestBusinessRuntimeConfirmationAndDependentResume(t *testing.T) {
	for _, accept := range []bool{false, true} {
		f, ctx := routeRuntime(t, strings.Replace(writeProposal, ".request", ".confirm", 1),
			strings.TrimSuffix(queryProposal, "}")+`,"depends_on":[0]}`)
		state := &fakeSkillStateStore{}
		ctx = ContextWithSkillStateStore(ctx, state)
		ctx = context.WithValue(ctx, "confirmed", true)
		out, schedule, err := f.engine.RunPlanInvoke(ctx, "确认", nil, "", &captureSink{})
		require.NoError(t, err)
		require.Equal(t, "needs_input", out.Metadata["outcome"])
		require.Contains(t, state.got.State["missing"], "confirmation")
		id := uuid.MustParse(strings.TrimPrefix(schedule.PlanID, routePlanPrefix))
		prompt, err := f.router.Pending(ctx, f.run, id, "goal_01")
		require.NoError(t, err)
		require.Error(t, f.engine.ResumeBusinessConfirmation(ctx, id, "goal_02", prompt, true, &captureSink{}))
		require.NoError(t, f.engine.ResumeBusinessConfirmation(ctx, id, "goal_01", prompt, accept, &captureSink{}))
		require.Error(t, f.engine.ResumeBusinessConfirmation(ctx, id, "goal_01", prompt, accept, &captureSink{}))
		require.Zero(t, f.writes.Load())
		require.Zero(t, f.reads.Load())
		goals, err := f.router.Current(ctx, f.run, id)
		require.NoError(t, err)
		if !accept {
			require.Equal(t, "denied", goals[0].Status)
			require.Equal(t, "skipped", goals[1].Status)
			continue
		}
		require.Equal(t, "awaiting_approval", goals[0].Status)
		require.Equal(t, "waiting", goals[1].Status)
		var row dbmodel.AgentCapabilityApproval
		require.NoError(t, f.db.Take(&row).Error)
		svc := NewCapabilityApprovalService(f.db)
		require.NoError(t, svc.Approve(ctx, businessApprovalScope(f.run), row.UUID, uuid.NewString()))
		resume, err := svc.LoadApprovedForResume(ctx, f.run.Env, f.run.Tenant.String(), f.run.Subject, f.run.Agent, f.run.Session, row.UUID)
		require.NoError(t, err)
		ctx, err = ContextWithCapabilityApprovals(ctx, []CapabilityApproval{resume.Approval})
		require.NoError(t, err)
		ctx = context.WithValue(ctx, "runtime_approved_resume", true)
		require.NoError(t, f.engine.RunApprovedResume(ctx, *schedule, &captureSink{}))
		require.Error(t, f.engine.RunApprovedResume(ctx, *schedule, &captureSink{}))
		require.EqualValues(t, 1, f.writes.Load())
		require.EqualValues(t, 1, f.reads.Load())
		require.EqualValues(t, 1, f.selections.Load())
	}
}

type businessTraceRecorder struct {
	trace.AgentTraceLogger
	nodes []trace.AgentTraceNodeResult
	final trace.AgentRunResult
}

func (rec *businessTraceRecorder) StartRun(_ context.Context, meta trace.AgentRunMeta) (*trace.AgentRunContext, error) {
	return &trace.AgentRunContext{Meta: meta}, nil
}
func (rec *businessTraceRecorder) StartNode(context.Context, trace.AgentTraceNode) error {
	return nil
}
func (rec *businessTraceRecorder) EndNode(_ context.Context, result trace.AgentTraceNodeResult) error {
	if result.NodeKind == "business_routing" {
		rec.nodes = append(rec.nodes, result)
	}
	return nil
}
func (rec *businessTraceRecorder) CompleteRun(_ context.Context, result trace.AgentRunResult) error {
	rec.final = result
	return nil
}
func (rec *businessTraceRecorder) AppendRunStateEvent(context.Context, trace.AgentRunMeta, string, any) error {
	return nil
}

func TestBusinessRuntimeTraceFollowsHistoryWithoutRawInput(t *testing.T) {
	f, ctx := routeRuntime(t, queryProposal, writeProposal, reviewProposal)
	rec := &businessTraceRecorder{}
	f.engine.mgr.SetAgentTraceLogger(rec)
	sink := &captureSink{}
	reply, plan, err := f.engine.RunPlanInvoke(ctx, "PRIVATE-123", nil, "", NewRunStateSink(ctx, sink))
	require.NoError(t, err)
	require.Equal(t, "partial", reply.Metadata["outcome"])
	require.Equal(t, "partial", rec.final.Attributes["outcome"])
	require.Equal(t, plan.PlanID, rec.final.PlanID)
	require.Equal(t, f.run.Revision.String(), rec.final.Attributes["runtime_plan_revision_uuid"])
	id := uuid.MustParse(strings.TrimPrefix(plan.PlanID, routePlanPrefix))
	history, err := f.router.History(ctx, f.run, id, 0)
	require.NoError(t, err)
	require.NotEmpty(t, history)
	require.Len(t, rec.nodes, len(history))
	for i, node := range rec.nodes {
		require.Equal(t, history[i].Goal, node.NodeRef)
		require.Equal(t, history[i].Reason, node.OutputSummary["reason_code"])
		require.Equal(t, history[i], node.OutputSummary["result"])
	}
	public := []routing.Event{}
	saved := &HistorySink{}
	for i, item := range sink.data {
		if state, ok := item.(dto.AgentTaskState); ok {
			event, ok := state.Result.(routing.Event)
			require.True(t, ok)
			require.Equal(t, event.Reason, state.ReasonCode)
			if state.Status != dto.AgentTaskStatusFailed {
				require.Nil(t, state.Error)
			}
			saved.captureRunStateTask(sink.events[i], state)
			public = append(public, event)
		}
	}
	require.Equal(t, history, public)
	require.Empty(t, saved.pending)
	tasks := saved.runState["tasks"].([]any)
	require.Len(t, tasks, 3)
	for i, status := range []string{dto.AgentTaskStatusCompleted, dto.AgentTaskStatusAwaitingParams, dto.AgentTaskStatusFailed} {
		item := mapFromAny(tasks[i])
		require.Equal(t, status, item["status"])
		require.Equal(t, item["result"].(routing.Event).Reason, item["reason_code"])
	}
	raw, err := json.Marshal([]any{rec.nodes, rec.final, sink.data})
	require.NoError(t, err)
	for _, private := range []string{"PRIVATE-123", f.obj.String(), "org.example.lab", "evidence_ref", "approval_uuid", "execution_token"} {
		require.NotContains(t, string(raw), private)
	}
	require.EqualValues(t, 1, f.reads.Load())
	require.Zero(t, f.writes.Load())
}

func TestT007EngineSessionRevision(t *testing.T) {
	f, ctx := routeRuntime(t)
	var task uuid.UUID
	for i, text := range []string{"列出最近更新的前 10 件商品", "只要已发布的", "改成按销量排序", "算了，取消销量排序"} {
		if i > 0 {
			f.run.ID, f.run.Message = uuid.New(), uuid.New()
			ctx = f.context(context.Background())
			f.run, _ = businessRun(ctx)
		}
		sink := &serviceSessionFinalSink{}
		require.NoError(t, f.engine.Run(ctx, text, nil, "", sink))
		reply, err := sink.result()
		require.NoError(t, err)
		var row m.RoutingPlan
		require.NoError(t, f.db.Where("run_uuid=?", f.run.ID).Take(&row).Error)
		record, err := f.router.Requirements(ctx, f.run, row.UUID)
		require.NoError(t, err)
		require.EqualValues(t, i+1, record.Revision)
		if i == 0 {
			task = record.Task
		} else {
			require.Equal(t, task, record.Task)
			require.Contains(t, reply, "调整")
			require.NotContains(t, reply, "routing.")
		}
	}
	require.EqualValues(t, 1, f.selections.Load())
	require.Zero(t, f.reads.Load()+f.writes.Load())
}
