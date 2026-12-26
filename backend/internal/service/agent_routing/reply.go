package agent_routing

import (
	"context"
	"time"

	q "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements"
	"github.com/google/uuid"
)

// 只解释当前步骤及其受阻的前置条件。权限不明确时不披露数据是否存在。
// 单步计划也可能只有未能绑定读取方的需求。
func coverageReason(c *q.BoundCoverage, index int) string {
	decisions := make(map[string]q.Decision, len(c.Items))
	var pending []string
	for _, d := range c.Items {
		decisions[d.ID] = d
		if len(c.Steps) == 1 && d.Status == "blocked" {
			pending = append(pending, d.ID)
		}
	}
	for _, u := range c.Steps[index].Uses {
		pending = append(pending, u.Item.String())
	}
	seen := map[string]bool{}
	reason := "unavailable"
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		d, ok := decisions[id]
		if !ok {
			return "unavailable"
		}
		pending = append(pending, d.BlockedBy...)
		switch d.Reason {
		case "unavailable", "version_changed":
			return "unavailable"
		case "denied":
			return "revoked"
		case "conflict":
			reason = "data_conflict"
		case "missing_data":
			if reason == "unavailable" {
				reason = "missing_data"
			}
		}
	}
	return reason
}

// ExecuteForReply 在记录节点结果和判断后续依赖之前核对写入回执。
// 断线补事件、归档和历史回读不经过此入口，也不会触发对账。
func (o *Router) ExecuteForReply(ctx context.Context, run Run, id uuid.UUID, goalID string) (Projection, error) {
	state, err := o.Execute(ctx, run, id, goalID)
	if err != nil || (state.Status != "executing" && (state.Status != "unknown" || state.Reason != "routing.reconciliation_required")) {
		return state, err
	}
	_, goals, err := o.read(ctx, run, id)
	if err != nil {
		return Projection{}, err
	}
	g, task, err := o.task(ctx, run, id, goals, goalID)
	if err != nil {
		return Projection{}, err
	}
	if task.Version != state.Version {
		return o.replay(ctx, run, goals, project(task))
	}
	if task.Operation == nil || g.Decision.Policy == nil {
		return state, nil
	}
	effect := g.Decision.Policy.Effect
	if effect != "write" && effect != "external" {
		return state, nil
	}
	// 仍在有效期内的调用由原持有者落账，避免并发覆盖结果。
	if task.Status == "executing" && time.Now().Before(task.ExpiresAt) {
		return state, nil
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	result, err := o.Reconcile(lookup, run, id, goalID)
	if err == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		return Projection{}, ctx.Err()
	}
	// 读取回执受阻或发生并发更新时，只回读原记录。结果不明不能报失败或重发。
	latest, err := findTask(o.registry.db.WithContext(ctx), run, id, g, false)
	if err != nil {
		return Projection{}, err
	}
	return o.replay(ctx, run, goals, project(latest))
}
