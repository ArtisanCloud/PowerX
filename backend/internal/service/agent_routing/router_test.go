package agent_routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type sampleHost struct {
	db          *gorm.DB
	sample      uuid.UUID
	query       r.Target
	write       r.Target
	resolver    r.Target
	reads       atomic.Int32
	writes      atomic.Int32
	judgments   atomic.Int32
	checks      atomic.Int32
	mu          sync.Mutex
	evidence    map[uuid.UUID]r.Evidence
	fault       string
	approval    uuid.UUID
	approved    bool
	proofDigest string
}

func businessFixture(t *testing.T) (context.Context, *Router, *testDirectory, Source, *sampleHost, Run) {
	t.Helper()
	ctx, registry, d, src, query := fixture(t)
	h := &sampleHost{db: registry.db, sample: uuid.New(), query: query, evidence: map[uuid.UUID]r.Evidence{},
		write: r.Target{Type: "capability", ID: src.Namespace + ".submit"}, resolver: r.Target{Type: "capability", ID: src.Namespace + ".decide"}}
	row := d.resources[query]
	row.PublicValues = map[string]string{"ready": "样品已完成", "submitted": "申请已提交"}
	d.resources[query] = row
	row.UUID, row.Target = uuid.New(), h.resolver
	row.Binding.CanResolve = true
	d.resources[h.resolver] = row
	row.UUID, row.Target = uuid.New(), h.write
	row.Binding = r.Binding{Version: "2.0", Policy: r.Policy{Effect: "write", Risk: "high", Confirmation: true, Approval: true}}
	d.resources[h.write] = row
	run := Run{Scope: d.scope, ID: uuid.New(), Revision: uuid.New(), Session: uuid.New(), Message: uuid.New(),
		Subject: Subject(ctx), Snapshot: uuid.New(), Deadline: time.Now().Add(time.Minute)}
	require.NoError(t, h.db.Exec("CREATE TABLE samples (tenant text, owner text, id text primary key, version text, status text)").Error)
	require.NoError(t, h.db.Exec("CREATE TABLE submissions (operation text primary key, tenant text, sample text, receipt text)").Error)
	require.NoError(t, h.db.Exec("INSERT INTO samples VALUES (?,?,?,?,?)", run.Tenant, run.Subject, h.sample, "v1", "ready").Error)
	router, err := NewRouter(registry, h, Options{MaxGoals: 8, MaxResolvers: 1, ResolverTimeout: time.Second, Resolver: h, Approvals: h})
	require.NoError(t, err)
	return ctx, router, d, src, h, run
}

func (h *sampleHost) Inspect(ctx context.Context, run Run, _ Resource, input map[string]any) (Object, error) {
	var version string
	if err := h.db.WithContext(ctx).Raw("SELECT version FROM samples WHERE tenant = ? AND owner = ? AND id = ?",
		run.Tenant, run.Subject, input["sample"]).Row().Scan(&version); err != nil {
		return Object{}, err
	}
	return Object{Tenant: run.Tenant, ID: h.sample, Version: version, Minimum: neutral}, nil
}

func (h *sampleHost) Invoke(ctx context.Context, c Call) (Receipt, error) {
	receipt := Receipt{Operation: c.Operation, Tenant: c.Run.Tenant, Object: c.Object.ID, Ref: uuid.New()}
	if c.Resource.Target == h.query {
		h.reads.Add(1)
		err := h.db.WithContext(ctx).Raw("SELECT status FROM samples WHERE tenant = ? AND owner = ? AND id = ? AND version = ?",
			c.Run.Tenant, c.Run.Subject, c.Object.ID, c.Object.Version).Row().Scan(&receipt.Value)
		ready := receipt.Value == "ready"
		receipt.Condition = &ready
		return receipt, err
	}
	if c.Resource.Target != h.write {
		return Receipt{}, ErrDenied
	}
	h.writes.Add(1)
	result := h.db.WithContext(ctx).Exec("INSERT INTO submissions SELECT ?, tenant, id, ? FROM samples WHERE tenant = ? AND owner = ? AND id = ? AND version = ?",
		c.Operation, receipt.Ref, c.Run.Tenant, c.Run.Subject, c.Object.ID, c.Object.Version)
	if result.Error != nil || result.RowsAffected != 1 || h.fault == "disconnect" {
		return Receipt{}, errors.New("lost response with private details")
	}
	receipt.Value = "submitted"
	return receipt, nil
}

func (h *sampleHost) Reconcile(ctx context.Context, c Call) (Receipt, error) {
	h.checks.Add(1)
	result := Receipt{Operation: c.Operation, Tenant: c.Run.Tenant, Object: c.Object.ID, Value: "submitted"}
	err := h.db.WithContext(ctx).Raw("SELECT receipt FROM submissions WHERE tenant = ? AND sample = ? AND operation = ?", c.Run.Tenant, c.Object.ID, c.Operation).Row().Scan(&result.Ref)
	return result, err
}

func (h *sampleHost) Read(ctx context.Context, call Call) ([]byte, error) {
	h.judgments.Add(1)
	if h.fault == "timeout" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	id := uuid.New()
	ev := r.Evidence{Scope: r.EvidenceScope{TenantUUID: call.Run.Tenant, InvocationUUID: call.Operation, ObjectUUID: call.Object.ID, ObjectVersion: call.Object.Version},
		CapabilityID: call.Resource.Target.ID, Version: call.Resource.Binding.Version, ExpiresAt: time.Now().Add(time.Minute),
		Result: r.ResolverResult{Choice: "review", ReasonCode: "production_started", EvidenceRef: id.String()}}
	switch h.fault {
	case "unknown":
		ev.Result.Choice = "other"
	case "tenant":
		ev.Scope.TenantUUID = uuid.New()
	case "call":
		ev.Scope.InvocationUUID = uuid.New()
	case "object":
		ev.Scope.ObjectVersion = "old"
	case "expired":
		ev.ExpiresAt = time.Now().Add(-time.Minute)
	case "oversize":
		return make([]byte, 8193), nil
	}
	h.mu.Lock()
	h.evidence[id] = ev
	h.mu.Unlock()
	return json.Marshal(ev.Result)
}

func (h *sampleHost) Evidence(_ context.Context, _ Run, _ Resource, id uuid.UUID) (r.Evidence, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.evidence[id], nil
}

func (h *sampleHost) Request(_ context.Context, _ *gorm.DB, _ Run, _ uuid.UUID, digest string) (uuid.UUID, error) {
	h.approval, h.proofDigest = uuid.New(), digest
	return h.approval, nil
}

func (h *sampleHost) Consume(_ context.Context, _ *gorm.DB, _ Run, _ uuid.UUID, id uuid.UUID, digest string) error {
	if !h.approved {
		return ErrAwaitApproval
	}
	if h.proofDigest != digest || h.approval != id {
		return ErrDenied
	}
	h.approved = false
	return nil
}

func samplePackage(ns string) []byte {
	body := strings.TrimSuffix(string(document(ns, 1)), "]}") + fmt.Sprintf(`,
		{"id":"%[1]s.change","category":"business_action","description":"打样申请",
		"actions":["%[1]s.request"],"examples":["发起申请"],
		"resolver":{"capability_id":"%[1]s.decide","choices":{"review":{"type":"capability","id":"%[1]s.submit"},"query":{"type":"capability","id":"%[1]s.status"}}},
		"policy":{"effect":"none","risk":"low","confirmation":false,"approval":false}}]}`, ns)
	return []byte(body)
}

func (h *sampleHost) register(t *testing.T, ctx context.Context, o *Router, src Source, g Scope) {
	t.Helper()
	_, err := o.registry.Publish(ctx, g, src, 0, samplePackage(src.Namespace))
	require.NoError(t, err)
}

func (h *sampleHost) selectText(goals ...proposal) Selector {
	return func(_ context.Context, _ string, _ []Candidate) ([]byte, error) {
		return json.Marshal(proposedPlan{Goals: goals})
	}
}

func (h *sampleHost) pick(id string) proposal {
	return proposal{Routes: []string{id}, Inputs: map[string]any{"sample": h.sample.String()}}
}

func TestResolverRequiresCompatibleAlternatives(t *testing.T) {
	for _, reason := range []string{"object", "fields"} {
		t.Run(reason, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			row := d.resources[h.write]
			if reason == "object" {
				row.RequiresObject = false
			} else {
				row.Fields = map[string]Field{"other": {Type: "string", Required: true}}
			}
			d.resources[h.write] = row
			_, err := o.registry.Publish(ctx, run.Scope, src, 0, samplePackage(src.Namespace))
			require.ErrorIs(t, err, ErrDependency)
			bound, err := o.Bound(ctx, run.Scope)
			require.NoError(t, err)
			require.False(t, bound)
		})
	}
}

func TestResolverRevalidatesAfterSelection(t *testing.T) {
	for _, reason := range []string{"revoked", "disabled", "changed_choice", "reactivated_resolver"} {
		t.Run(reason, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			selectAndRevoke := func(ctx context.Context, text string, choices []Candidate) ([]byte, error) {
				require.Len(t, choices, 2)
				switch reason {
				case "revoked":
					d.denied = true
				case "disabled":
					_, err := o.registry.Disable(ctx, run.Scope, src, 1)
					require.NoError(t, err)
				case "changed_choice":
					delete(d.resources, h.write)
				case "reactivated_resolver":
					current := d.resources[h.resolver]
					current.Activation = uuid.NewString()
					d.resources[h.resolver] = current
				}
				return h.selectText(h.pick(src.Namespace+".change"))(ctx, text, choices)
			}
			p, _, err := o.Plan(ctx, run, Request{Text: "select"}, selectAndRevoke)
			require.NoError(t, err)
			require.Equal(t, "blocked", p.Goals[0].Outcome)
			states, err := o.Current(ctx, run, p.ID)
			require.NoError(t, err)
			require.Equal(t, "routing.revoked", states[0].Reason)
			require.Zero(t, h.judgments.Load()+h.reads.Load()+h.writes.Load())
		})
	}
}

func TestStaticActionAndTextReadSameBusinessRow(t *testing.T) {
	ctx, router, dir, src, h, run := businessFixture(t)
	_, handled, err := router.Plan(ctx, run, Request{Text: "legacy"}, nil)
	require.NoError(t, err)
	require.False(t, handled)
	h.register(t, ctx, router, src, run.Scope)
	other, _ := dir.register("org.example.service")
	_, err = router.registry.Publish(ctx, run.Scope, other, 1, document(other.Namespace, 1))
	require.NoError(t, err)
	selector := func(ctx context.Context, msg string, options []Candidate) ([]byte, error) {
		require.Len(t, options, 3)
		require.Equal(t, "一个不在示例中的表达", msg)
		return h.selectText(h.pick(src.Namespace+".query"))(ctx, msg, options)
	}
	action, err := DecodeAction([]byte(fmt.Sprintf(`{"action":"%s.check","inputs":{"sample":"%s"}}`, src.Namespace, h.sample)))
	require.NoError(t, err)
	for _, req := range []Request{{Action: action}, {Text: "一个不在示例中的表达"}} {
		run.ID, run.Revision = uuid.New(), uuid.New()
		plan, handled, err := router.Plan(ctx, run, req, selector)
		require.NoError(t, err)
		require.True(t, handled)
		require.Equal(t, "selected", plan.Goals[0].Outcome)
		p, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "completed", p.Status)
		require.Equal(t, "样品已完成", p.Value)
		replay, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, p, replay)
	}
	require.EqualValues(t, 2, h.reads.Load())
	require.Zero(t, h.writes.Load())
	require.Zero(t, h.judgments.Load())
}

func TestInputAmbiguityAndForgedSelections(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	for _, invalid := range []string{
		`{"action":"x","inputs":{},"tenant_uuid":"x"}`,
		`{"action":"x","inputs":{},"target":"x"}`,
		`{"action":"x","inputs":{},"action":"y"}`,
		`{"action":"x","inputs":null}`,
	} {
		_, err := DecodeAction([]byte(invalid))
		require.Error(t, err)
	}
	query := src.Namespace + ".query"
	for _, tc := range []struct {
		goal proposal
		want string
	}{
		{proposal{Routes: []string{query, src.Namespace + ".change"}, Inputs: map[string]any{}}, "clarify"},
		{proposal{Routes: []string{query}, Inputs: map[string]any{}}, "clarify"},
		{proposal{Routes: []string{query}, Inputs: map[string]any{"sample": uuid.NewString()}}, "blocked"},
		{proposal{Routes: []string{query}, Inputs: map[string]any{"is_root": true}}, "blocked"},
		{proposal{Routes: []string{query}, Inputs: map[string]any{}, DependsOn: []int{0}}, "blocked"},
		{h.pick("unregistered"), "blocked"},
	} {
		run.ID = uuid.New()
		plan, _, err := o.Plan(ctx, run, Request{Text: "test"}, h.selectText(tc.goal))
		require.NoError(t, err)
		p, err := o.Execute(ctx, run, plan.ID, "goal_01")
		require.NoError(t, err)
		require.Equal(t, tc.want, p.Status)
	}
	for _, id := range []string{"", src.Namespace + ".query", src.Namespace + ".check "} {
		run.ID = uuid.New()
		plan, _, err := o.Plan(ctx, run, Request{Action: &Action{ID: id}}, nil)
		require.NoError(t, err)
		require.Equal(t, "blocked", plan.Goals[0].Outcome)
	}
	require.Zero(t, h.judgments.Load()+h.reads.Load()+h.writes.Load())
}

func TestPluginAgentMultipleRoutesFilterUnavailableTarget(t *testing.T) {
	ctx, router, dir, src, h, run := businessFixture(t)
	h.register(t, ctx, router, src, run.Scope)
	query, change := src.Namespace+".query", src.Namespace+".change"
	ask := func(want ...string) {
		t.Helper()
		run.ID, run.Revision, run.Message = uuid.New(), uuid.New(), uuid.New()
		selectQuery := func(ctx context.Context, text string, options []Candidate) ([]byte, error) {
			var visible []string
			for _, option := range options {
				visible = append(visible, option.ID)
			}
			require.ElementsMatch(t, want, visible)
			return h.selectText(h.pick(query))(ctx, text, options)
		}
		plan, handled, err := router.Plan(ctx, run, Request{Text: "查询进度"}, selectQuery)
		require.NoError(t, err)
		require.True(t, handled)
		require.Len(t, plan.Goals, 1)
		result, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "completed", result.Status)
		require.Equal(t, "样品已完成", result.Value)
	}
	ask(query, change)

	// 写目标不可用时，关联路由从候选中消失，显式动作也不能绕过检查。
	delete(dir.resources, h.write)
	ask(query)
	run.ID, run.Revision, run.Message = uuid.New(), uuid.New(), uuid.New()
	action := &Action{ID: src.Namespace + ".request", Inputs: map[string]any{"sample": h.sample.String()}}
	plan, handled, err := router.Plan(ctx, run, Request{Action: action}, nil)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, plan.Goals, 1)
	require.Equal(t, "blocked", plan.Goals[0].Outcome)
	require.EqualValues(t, 2, h.reads.Load())
	require.Zero(t, h.judgments.Load())
	require.Zero(t, h.writes.Load())
}
