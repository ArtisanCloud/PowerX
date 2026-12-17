package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	aschema "github.com/ArtisanCloud/PowerX/internal/server/agent/schemas"
	flowschema "github.com/ArtisanCloud/PowerX/pkg/corex/flow/schemas"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
)

// TaskGuard sees the materialized inputs on every execution attempt, including
// ExecutePlanTask, which deliberately does not install synchronous plan hooks.
type TaskGuard func(context.Context, flowschema.PlanTask, aschema.ExecutionMeta) error

type taskGuardKey struct{}
type executingTaskKey struct{}

func WithTaskGuard(ctx context.Context, guard TaskGuard) context.Context {
	return context.WithValue(ctx, taskGuardKey{}, guard)
}

func ExecutingTask(ctx context.Context) (flowschema.PlanTask, bool) {
	task, ok := ctx.Value(executingTaskKey{}).(flowschema.PlanTask)
	return task, ok
}

var ErrTaskScope = errors.New("agent task authorization scope mismatch")

func authorizePlanTask(ctx context.Context, task flowschema.PlanTask, meta aschema.ExecutionMeta) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	task.NodeKind = planTaskKind(task)
	task.NodeRef = planTaskRef(task)
	guard, ok := ctx.Value(taskGuardKey{}).(TaskGuard)
	if !ok || guard == nil {
		// Older internal plans can still use unversioned tools. A reference
		// to a frozen capability is never executable without its snapshot.
		if task.NodeKind == "tooling" && (task.Params["capability_uuid"] != nil || meta.Metadata["idempotency_key"] != nil) {
			return nil, ErrTaskScope
		}
	} else {
		if err := checkTaskIdentity(ctx, task, meta); err != nil {
			return nil, err
		}
		if err := guard(ctx, task, meta); err != nil {
			return nil, err
		}
	}
	return context.WithValue(ctx, executingTaskKey{}, task), nil
}

func checkTaskIdentity(ctx context.Context, task flowschema.PlanTask, meta aschema.ExecutionMeta) error {
	tenant := firstNonEmpty(reqctx.GetTenantUUID(ctx), meta.TenantUUID)
	agentID := firstPositiveUint64(asUint64(ctx.Value("agent_numeric_id")), asUint64(meta.Metadata["agent_id"]))
	claims := map[string]string{
		"tenant_uuid": tenant, "user_uuid": reqctx.GetUserUUID(ctx),
		"member_uuid": reqctx.GetMemberUUID(ctx), "agent_uuid": asString(ctx.Value("agent_uuid")),
		"session_uuid": asString(ctx.Value("session_uuid")), "message_uuid": asString(ctx.Value("message_uuid")),
		"env": firstNonEmpty(reqctx.GetEnv(ctx), asString(ctx.Value("env"))),
	}
	if (meta.TenantUUID != "" && tenant != meta.TenantUUID) ||
		(asUint64(meta.Metadata["agent_id"]) != 0 && agentID != asUint64(meta.Metadata["agent_id"])) {
		return ErrTaskScope
	}
	nested, _ := task.Params["context"].(map[string]any)
	payload, _ := task.Params["payload"].(map[string]any)
	for _, data := range []map[string]any{task.Params, nested, payload} {
		for key, expected := range claims {
			if value, present := data[key]; present && (expected == "" || strings.TrimSpace(fmt.Sprint(value)) != expected) {
				return ErrTaskScope
			}
		}
		for key, expected := range map[string]uint64{"agent_id": agentID, "parent_agent_id": agentID, "member_id": reqctx.GetMemberID(ctx), "current_member_id": reqctx.GetMemberID(ctx)} {
			if value, present := data[key]; present && (expected == 0 || fmt.Sprint(value) != fmt.Sprint(expected)) {
				return ErrTaskScope
			}
		}
		if _, present := data["is_root"]; present {
			return ErrTaskScope
		}
	}
	return nil
}

type taskGuardError struct{ error }

func (e *taskGuardError) Unwrap() error { return e.error }

// DenyTask prevents execution policies from retrying or swallowing a denial
// discovered while resolving a nested capability.
func DenyTask(err error) error { return &taskGuardError{err} }
