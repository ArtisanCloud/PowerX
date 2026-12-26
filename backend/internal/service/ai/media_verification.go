package ai

import (
	"context"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	agent "github.com/ArtisanCloud/PowerX/internal/service/agent"
	cap "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/ai"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
)

// ImageTrial 的目标必须与管理员看到的已保存版本完全一致。
type ImageTrial struct {
	Env            string        `json:"env"`
	Kind           string        `json:"kind"`
	BindingUUID    string        `json:"binding_uuid"`
	ConfigDigest   string        `json:"config_digest"`
	ModelKey       string        `json:"model_key"`
	Inputs         []ContentItem `json:"inputs"`
	IdempotencyKey string        `json:"idempotency_key"`
	ConfirmCost    bool          `json:"confirm_cost"`
}

func matchesTrial(row *m.MediaTask, trial *ImageTrial) bool {
	if trial == nil {
		return row.TrialKind == ""
	}
	return row.TrialKind == trial.Kind && row.BindingUUID == trial.BindingUUID && row.ConfigDigest == trial.ConfigDigest && row.Env == trial.Env
}

// SubmitImageTrial 复用正式授权、参数、幂等、登记、执行、转存与推送链路。只允许管理端发起。
func (s *MediaRuntime) SubmitImageTrial(ctx context.Context, in ImageTrial) (*MediaTaskView, error) {
	if cap.ServiceCredential(ctx) || !in.ConfirmCost {
		return nil, MediaError(403, "AI_TRIAL_CONFIRMATION_REQUIRED")
	}
	if !validMediaTaskID(in.BindingUUID) || len(in.ConfigDigest) != 64 || !validMediaTaskID(in.IdempotencyKey) {
		return nil, MediaError(422, "AI_TRIAL_INVALID")
	}
	if err := s.AuthorizeRead(ctx); err != nil {
		return nil, err
	}
	refs := len(buildImageRefParts(in.Inputs))
	kind := "text_to_image"
	if refs == 1 {
		kind = "image_edit"
	} else if refs > 1 {
		kind = "multi_reference"
	}
	if in.Kind != kind {
		return nil, MediaError(422, "AI_TRIAL_INVALID")
	}
	return s.submit(ctx, MediaSubmitInput{ModelKey: in.ModelKey, Inputs: in.Inputs, Params: map[string]any{"n": 1}, Capability: catalog.ImageGeneration, IdempotencyKey: in.IdempotencyKey}, &in)
}

type Verification struct {
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	Verified   bool      `json:"verified"`
	Protocol   string    `json:"protocol"`
	HTTPStatus int       `json:"upstream_status,omitempty"`
	LatencyMS  int64     `json:"latency_ms"`
	UpdatedAt  time.Time `json:"updated_at"`
	ErrorCode  string    `json:"error_code,omitempty"`
	TaskUUID   string    `json:"task_uuid,omitempty"`
}

func (s *Service) verifications(ctx context.Context, tenant, env string, versions map[string]string, subject string) (map[string][]Verification, error) {
	out := map[string][]Verification{}
	ids := []string{}
	for id := range versions {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := repo.NewMediaTaskRepository(s.db).LatestTrials(ctx, tenant, env, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		v := Verification{Kind: row.TrialKind, Status: row.Status, Protocol: row.ProtocolID, HTTPStatus: row.ProviderStatus, LatencyMS: row.ProviderLatencyMS, UpdatedAt: row.UpdatedAt, ErrorCode: row.ErrorCode}
		if versions[row.BindingUUID] != row.ConfigDigest {
			v.Status = "stale"
		}
		v.Verified = v.Status == "succeeded"
		if subject != "" && row.Subject == subject {
			v.TaskUUID = row.UUID.String()
		}
		out[row.BindingUUID] = append(out[row.BindingUUID], v)
	}
	return out, nil
}

// BindingVerifications 只允许当前租户的管理端查看授权范围内的任务标识。
func (s *Service) BindingVerifications(ctx context.Context, env string, items []agent.BindingView) (map[string][]Verification, error) {
	tenant := reqctx.GetTenantUUID(ctx)
	if tenant == "" || cap.ServiceCredential(ctx) {
		return nil, MediaError(403, "AI_FORBIDDEN")
	}
	subject, _ := s.AuthorizeMedia(ctx, tenant, MediaTaskReadCapability)
	versions := map[string]string{}
	for _, item := range items {
		versions[item.BindingUUID] = item.ConfigDigest
	}
	return s.verifications(ctx, tenant, env, versions, subject)
}
