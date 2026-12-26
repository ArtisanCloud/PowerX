package agent_routing

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT007BeforeSelectionAndReconnect(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	req := Request{Text: "查进度，必须满足 PRIVATE-X"}
	calls := 0
	var captured intakeRecord
	choose := func(ctx context.Context, text string, candidates []Candidate) ([]byte, error) {
		calls++
		var row m.RoutingPlan
		require.NoError(t, planQuery(h.db, run).Take(&row).Error)
		require.Equal(t, "planning", row.Status)
		require.NoError(t, json.Unmarshal(row.Goals, &captured))
		require.Len(t, captured.Active, 2)
		require.NotContains(t, string(row.Goals), "PRIVATE-X")
		require.Equal(t, run.Message, captured.Message)
		_, err := o.Load(ctx, run, row.UUID)
		require.Error(t, err)
		return []byte(`{"goals":[]}`), nil
	}
	p, handled, err := o.PlanSession(ctx, run, req, choose)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "no_match", p.Goals[0].Outcome)
	restored, err := NewRouter(o.registry, h, o.options)
	require.NoError(t, err)
	again, _, err := restored.PlanSession(ctx, run, req, choose)
	require.NoError(t, err)
	require.Equal(t, p, again)
	intake, err := restored.Requirements(ctx, run, p.ID)
	require.NoError(t, err)
	require.Equal(t, &captured.Intake, intake)
	_, _, err = restored.PlanSession(ctx, run, Request{Text: "篡改"}, choose)
	require.ErrorIs(t, err, ErrConflict)
	duplicate := nextReadTurn(run)
	duplicate.Message = run.Message
	_, _, err = restored.PlanSession(ctx, duplicate, req, choose)
	require.ErrorIs(t, err, ErrConflict)
	require.Equal(t, 1, calls)
	history, err := restored.History(ctx, run, p.ID, 0)
	require.NoError(t, err)
	public, _ := json.Marshal([]any{history, p})
	for _, secret := range []string{"PRIVATE-X", run.Message.String(), captured.Active[0].Fingerprint, "Intake"} {
		require.NotContains(t, string(public), secret)
	}
	var count int64
	require.NoError(t, h.db.Model(&m.RoutingPlan{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestT007Amendments(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	var records []*q.Intake
	var first Run
	for n, text := range []string{"帮我查询最近十个商品", "只要已发布的", "改成按销量排序", "算了，取消销量排序", "不要发通知"} {
		run = nextReadTurn(run)
		if n == 0 {
			first = run
		}
		p, _, err := o.PlanSession(ctx, run, Request{Text: text}, h.selectText([]proposal{}...))
		require.NoError(t, err)
		r, err := o.Requirements(ctx, run, p.ID)
		require.NoError(t, err)
		require.EqualValues(t, n+1, r.Revision)
		if n > 0 {
			require.Equal(t, records[0].Task, r.Task)
			require.Equal(t, records[n-1].Plan, *r.Previous)
			require.Equal(t, "clarify", p.Goals[0].Outcome)
		}
		records = append(records, r)
	}
	var order uuid.UUID
	for _, f := range records[2].Active {
		if f.Kind == "order" {
			order = f.ID
		}
	}
	require.NotEqual(t, uuid.Nil, order)
	require.Len(t, records[3].Changes, 1)
	require.Equal(t, order, records[3].Changes[0].Item)
	require.Equal(t, "withdrawn", records[3].Changes[0].Reason)
	require.Equal(t, records[1].Active, records[3].Active)
	last := records[4].Active
	require.True(t, last[len(last)-1].Negative)
	original, err := o.Requirements(ctx, first, records[0].Plan)
	require.NoError(t, err)
	require.Equal(t, records[0], original)
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestT007UndoCorrection(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	var history []*q.Intake
	for _, text := range []string{"按近 30 天销量列出我能查看的前 10 件商品", "可以，改按最近更新时间，先给我看一件", "撤回上一条"} {
		run = nextReadTurn(run)
		p, _, err := o.PlanSession(ctx, run, Request{Text: text}, h.selectText([]proposal{}...))
		require.NoError(t, err)
		r, err := o.Requirements(ctx, run, p.ID)
		require.NoError(t, err)
		history = append(history, r)
	}
	require.EqualValues(t, 3, history[2].Revision)
	require.Equal(t, history[0].Active, history[2].Active)
	require.Len(t, history[2].Changes, 5)
	require.NotEqual(t, history[0].Plan, history[2].Plan)
	require.Zero(t, h.reads.Load()+h.writes.Load())
}

func TestT007ScopeAndExpiry(t *testing.T) {
	for _, change := range []string{"session", "user", "member", "expired", "new_goal", "form", "tamper"} {
		t.Run(change, func(t *testing.T) {
			ctx, o, _, src, h, run := businessFixture(t)
			h.register(t, ctx, o, src, run.Scope)
			req := Request{Text: "查进度，不能外发"}
			if change == "form" {
				req = Request{Action: &Action{ID: src.Namespace + ".check", Inputs: map[string]any{"sample": h.sample.String()}}}
			}
			first, _, err := o.PlanSession(ctx, run, req, h.selectText([]proposal{}...))
			require.NoError(t, err)
			original, err := o.Requirements(ctx, run, first.ID)
			require.NoError(t, err)
			next := nextReadTurn(run)
			text := "补充新的限制"
			switch change {
			case "session":
				next.Session = uuid.New()
			case "user":
				next.Subject = uuid.NewString()
				ctx = reqctx.WithUserUUID(ctx, next.Subject)
			case "member":
				ctx = reqctx.WithMemberUUID(ctx, uuid.NewString())
			case "expired":
				require.NoError(t, h.db.Model(&m.RoutingTask{}).Where("plan_uuid=?", first.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			case "new_goal":
				text = "帮我查另一个订单"
			case "form":
				require.Equal(t, "/inputs/sample", original.Active[1].Path)
				raw, _ := json.Marshal(original)
				require.NotContains(t, string(raw), h.sample.String())
			case "tamper":
				row, goals, err := loadPlan(h.db, run)
				require.NoError(t, err)
				goals[0].Intake.Active[0].End++
				raw, _ := json.Marshal(goals)
				require.NoError(t, h.db.Model(row).Update("goals", string(raw)).Error)
				_, err = o.Requirements(ctx, run, first.ID)
				require.Error(t, err)
				_, _, err = o.PlanSession(ctx, next, Request{Text: text}, nil)
				require.Error(t, err)
				return
			}
			second, _, err := o.PlanSession(ctx, next, Request{Text: text}, h.selectText([]proposal{}...))
			require.NoError(t, err)
			r, err := o.Requirements(ctx, next, second.ID)
			require.NoError(t, err)
			require.NotEqual(t, original.Task, r.Task)
			require.Nil(t, r.Previous)
			require.EqualValues(t, 1, r.Revision)
			_, err = o.Requirements(ctx, next, first.ID)
			require.Error(t, err)
		})
	}
}

func TestT007RevisionStopsPendingConfirmation(t *testing.T) {
	ctx, o, _, src, h, run := businessFixture(t)
	h.register(t, ctx, o, src, run.Scope)
	p, _, err := o.PlanSession(ctx, run, Request{Text: "申请变更"}, h.selectText(h.pick(src.Namespace+".change")))
	require.NoError(t, err)
	step := p.Goals[0].ID
	before, err := o.Execute(ctx, run, p.ID, step)
	require.NoError(t, err)
	require.Equal(t, "awaiting_confirmation", before.Status)
	prompt, err := o.Pending(ctx, run, p.ID, step)
	require.NoError(t, err)
	_, _, err = o.PlanSession(ctx, nextReadTurn(run), Request{Text: "不要提交，只预览"}, nil)
	require.NoError(t, err)
	require.Error(t, o.Confirm(ctx, run, p.ID, prompt, true))
	after, err := o.Execute(ctx, run, p.ID, step)
	require.NoError(t, err)
	require.Equal(t, "skipped", after.Status)
	require.Zero(t, h.writes.Load())
}
