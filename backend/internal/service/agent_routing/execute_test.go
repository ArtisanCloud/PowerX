package agent_routing

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestResolverStrictEvidenceAndBudget(t *testing.T) {
	ctx, router, _, src, h, run := businessFixture(t)
	h.register(t, ctx, router, src, run.Scope)
	change := h.pick(src.Namespace + ".change")
	for _, fault := range []string{"unknown", "tenant", "call", "object", "expired", "timeout", "oversize"} {
		run.ID, h.fault = uuid.New(), fault
		router.options.ResolverTimeout = 100 * time.Millisecond
		before := h.judgments.Load()
		req := Request{Text: "prepare"}
		plan, _, err := router.Plan(ctx, run, req, h.selectText(change))
		require.NoError(t, err)
		require.Equal(t, "blocked", plan.Goals[0].Outcome, fault)
		again, _, err := router.Plan(ctx, run, req, nil)
		require.NoError(t, err)
		require.Equal(t, plan.ID, again.ID)
		require.Equal(t, before+1, h.judgments.Load())
		p, err := router.Execute(ctx, run, plan.ID, plan.Goals[0].ID)
		require.NoError(t, err)
		require.Equal(t, "blocked", p.Status)
		if fault == "timeout" {
			require.Equal(t, "routing.resolver_timeout", p.Reason)
		}
	}
	run.ID, h.fault = uuid.New(), ""
	plan, _, err := router.Plan(ctx, run, Request{Text: "two"}, h.selectText(change, change))
	require.NoError(t, err)
	require.Equal(t, "selected", plan.Goals[0].Outcome)
	p, err := router.Execute(ctx, run, plan.ID, plan.Goals[1].ID)
	require.NoError(t, err)
	require.Equal(t, "routing.resolver_budget", p.Reason)
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestConditionsConfirmationUnknownAndReplay(t *testing.T) {
	ctx, o, d, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	read, change := h.pick(src.Namespace+".query"), h.pick(src.Namespace+".change")
	change.DependsOn, change.When = []int{0}, "if_true"
	skip := read
	skip.DependsOn, skip.When = []int{0}, "if_false"
	plan, _, err := o.Plan(ctx, run, Request{Text: "three"}, h.selectText(read, change, skip))
	require.NoError(t, err)
	execute := func(i int) Projection {
		p, err := o.Execute(ctx, run, plan.ID, plan.Goals[i].ID)
		require.NoError(t, err)
		return p
	}
	_, err = o.Execute(ctx, run, plan.ID, plan.Goals[1].ID)
	require.ErrorIs(t, err, ErrPrerequisite)
	waiting, err := o.Current(ctx, run, plan.ID)
	require.NoError(t, err)
	require.Equal(t, "waiting", waiting[1].Status)
	require.Equal(t, "routing.prerequisite_pending", waiting[1].Reason)
	require.Equal(t, "completed", execute(0).Status)
	require.Equal(t, "skipped", execute(2).Status)
	require.EqualValues(t, 1, h.reads.Load())
	require.Equal(t, "awaiting_confirmation", execute(1).Status)
	prompt, err := o.Pending(ctx, run, plan.ID, plan.Goals[1].ID)
	require.NoError(t, err)
	wrong := reqctx.WithUserUUID(ctx, uuid.NewString())
	require.Error(t, o.Confirm(wrong, run, plan.ID, prompt, true))
	require.NoError(t, o.Confirm(ctx, run, plan.ID, prompt, true))
	require.Error(t, o.Confirm(ctx, run, plan.ID, prompt, true))
	require.Equal(t, "awaiting_approval", execute(1).Status)
	require.Equal(t, "awaiting_approval", execute(1).Status)
	require.Zero(t, h.writes.Load())
	h.fault, h.approved = "disconnect", true
	require.Equal(t, "unknown", execute(1).Status)
	require.Equal(t, "unknown", execute(1).Status)
	require.EqualValues(t, 1, h.writes.Load())
	// A fresh revision and even a fresh pair of user and admin decisions
	// cannot reissue an operation whose original response was lost.
	revised := run
	revised.Revision = uuid.New()
	h.fault = ""
	next, _, err := o.Plan(ctx, revised, Request{Text: "try again"}, h.selectText(h.pick(src.Namespace+".change")))
	require.NoError(t, err)
	retry := func() Projection {
		p, err := o.Execute(ctx, revised, next.ID, next.Goals[0].ID)
		require.NoError(t, err)
		return p
	}
	require.Equal(t, "awaiting_confirmation", retry().Status)
	fresh, err := o.Pending(ctx, revised, next.ID, next.Goals[0].ID)
	require.NoError(t, err)
	require.Error(t, o.Confirm(ctx, revised, next.ID, prompt, true))
	require.NoError(t, o.Confirm(ctx, revised, next.ID, fresh, true))
	require.Equal(t, "awaiting_approval", retry().Status)
	h.approved = true
	require.Equal(t, "routing.operation_exists", retry().Reason)
	require.EqualValues(t, 1, h.writes.Load())
	before, err := o.History(ctx, run, plan.ID, 0)
	require.NoError(t, err)
	expired := run
	expired.Deadline = time.Now().Add(-time.Minute)
	_, err = o.Reconcile(wrong, expired, plan.ID, plan.Goals[1].ID)
	require.Error(t, err)
	d.denied = true
	_, err = o.Reconcile(ctx, expired, plan.ID, plan.Goals[1].ID)
	require.Error(t, err)
	d.denied = false
	// A different activation on an unselected alternative also revokes a
	// receipt lookup. Never address the current process with the old reference.
	previous := d.resources[h.query]
	newProcess := previous
	newProcess.Activation = uuid.NewString()
	d.resources[h.query] = newProcess
	_, err = o.Reconcile(ctx, expired, plan.ID, plan.Goals[1].ID)
	require.ErrorIs(t, err, ErrDenied)
	d.resources[h.query] = previous
	require.Zero(t, h.checks.Load())
	restored, err := NewRouter(o.registry, h, o.options)
	require.NoError(t, err)
	result, err := restored.Reconcile(ctx, expired, plan.ID, plan.Goals[1].ID)
	require.NoError(t, err)
	replayed, err := restored.Reconcile(ctx, expired, plan.ID, plan.Goals[1].ID)
	require.Equal(t, result, replayed)
	require.NoError(t, err)
	require.Equal(t, "completed", result.Status)
	require.Equal(t, "申请已提交", result.Value)
	require.Equal(t, result, execute(1))
	since, err := o.History(ctx, run, plan.ID, before[len(before)-1].Cursor)
	require.NoError(t, err)
	require.Len(t, since, 1)
	require.Equal(t, result, since[0].Projection)
	all, err := o.History(ctx, run, plan.ID, 0)
	require.NoError(t, err)
	require.Equal(t, all, append(before, since...))
	raw, err := json.Marshal(all)
	require.NoError(t, err)
	for _, secret := range []string{h.sample.String(), h.approval.String(), run.Subject, "private details", h.proofDigest, src.Namespace} {
		require.NotContains(t, string(raw), secret)
	}
	_, err = o.History(wrong, run, plan.ID, 0)
	require.Error(t, err)
	require.EqualValues(t, 1, h.checks.Load())
	require.EqualValues(t, 1, h.writes.Load())
	var writes int
	require.NoError(t, h.db.Raw("SELECT count(*) FROM submissions").Row().Scan(&writes))
	require.Equal(t, 1, writes)
}

func TestQueuedTaskRevalidatesLiveAuthority(t *testing.T) {
	for _, cause := range []string{"revoked", "disabled", "object", "actor", "tenant", "agent", "target", "unselected_choice", "reactivated_choice", "reinstalled_resolver", "approval", "scope", "confirmation"} {
		t.Run(cause, func(t *testing.T) {
			ctx, o, d, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			plan, _, err := o.Plan(ctx, run, Request{Action: &Action{ID: src.Namespace + ".request", Inputs: h.pick("").Inputs}}, nil)
			require.NoError(t, err)
			id := plan.Goals[0].ID
			_, err = o.Execute(ctx, run, plan.ID, id)
			require.NoError(t, err)
			prompt, err := o.Pending(ctx, run, plan.ID, id)
			require.NoError(t, err)
			require.NoError(t, o.Confirm(ctx, run, plan.ID, prompt, cause != "confirmation"))
			p, err := o.Execute(ctx, run, plan.ID, id)
			require.NoError(t, err)
			if cause != "confirmation" {
				require.Equal(t, "awaiting_approval", p.Status)
			}
			h.approved = true
			switch cause {
			case "revoked":
				d.denied = true
			case "disabled":
				_, err := o.registry.Disable(ctx, run.Scope, src, 1)
				require.NoError(t, err)
			case "object":
				require.NoError(t, h.db.Exec("UPDATE samples SET version = 'v2'").Error)
			case "actor":
				ctx = reqctx.WithUserUUID(ctx, uuid.NewString())
			case "tenant":
				ctx = reqctx.WithTenantUUID(ctx, uuid.NewString())
			case "agent":
				run.Agent = uuid.New()
			case "target":
				delete(d.resources, h.write)
			case "unselected_choice":
				delete(d.resources, h.query)
			case "reactivated_choice":
				other := d.resources[h.query]
				other.Activation = uuid.NewString()
				d.resources[h.query] = other
			case "reinstalled_resolver":
				resolver := d.resources[h.resolver]
				resolver.Installation = uuid.NewString()
				d.resources[h.resolver] = resolver
			case "approval":
				h.proofDigest = "wrong"
			case "scope":
				run.Session = uuid.New()
			}
			p, err = o.Execute(ctx, run, plan.ID, id)
			require.True(t, err != nil || p.Status == "denied")
			if cause == "unselected_choice" || cause == "reactivated_choice" || cause == "reinstalled_resolver" {
				require.NoError(t, err)
				require.Equal(t, "routing.revoked", p.Reason)
				require.True(t, h.approved, "must not consume the approval after revocation")
				require.EqualValues(t, 1, h.judgments.Load())
				require.Zero(t, h.reads.Load())
			}
			require.Zero(t, h.writes.Load())
		})
	}
}

func TestConcurrentPlanningAndExecutionDoNotReplay(t *testing.T) {
	ctx, router, _, src, h, run := businessFixture(t)
	h.register(t, ctx, router, src, run.Scope)
	change := h.pick(src.Namespace + ".change")
	req := Request{Text: "one request"}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = router.Plan(ctx, run, req, h.selectText(change))
		}()
	}
	wg.Wait()
	plan, _, err := router.Plan(ctx, run, req, nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, h.judgments.Load())
	id := plan.Goals[0].ID
	_, err = router.Execute(ctx, run, plan.ID, id)
	require.NoError(t, err)
	prompt, err := router.Pending(ctx, run, plan.ID, id)
	require.NoError(t, err)
	require.NoError(t, router.Confirm(ctx, run, plan.ID, prompt, true))
	_, err = router.Execute(ctx, run, plan.ID, id)
	require.NoError(t, err)
	h.approved = true
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = router.Execute(ctx, run, plan.ID, id)
		}()
	}
	wg.Wait()
	current, err := router.Current(ctx, run, plan.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", current[0].Status)
	require.EqualValues(t, 1, h.writes.Load())
	_, _, err = router.Plan(ctx, run, Request{Text: strings.ToUpper(req.Text)}, h.selectText(change))
	require.ErrorIs(t, err, ErrConflict)
}
