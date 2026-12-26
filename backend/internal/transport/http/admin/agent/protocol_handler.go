package agent

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/contract"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	agentsvc "github.com/ArtisanCloud/PowerX/internal/service/agent"
	aisvc "github.com/ArtisanCloud/PowerX/internal/service/ai"
	capabilitysvc "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/gin-gonic/gin"
)

// 仅供已通过管理角色校验的管理员操作。错误响应不得回显数据库、凭据或上游正文。
func protocolResponse(c *gin.Context, value any, err error) {
	c.Header("Cache-Control", "no-store")
	if err == nil {
		dto.ResponseSuccess(c, value)
		return
	}
	code := dto.CodeOf(err)
	if code == "" {
		err = aisvc.MediaError(503, "AI_DEPENDENCY_UNAVAILABLE")
		code = dto.CodeOf(err)
	}
	dto.ResponseErrorWithDetails(c, dto.StatusCode(err), code, aisvc.MediaError(dto.StatusCode(err), code), dto.DetailsOf(err))
}

func protocolRequest(c *gin.Context, in any) (tenant, env string, ok bool) {
	if capabilitysvc.ServiceCredential(c.Request.Context()) {
		protocolResponse(c, nil, aisvc.MediaError(403, "AI_MODEL_SYNC_ADMIN_REQUIRED"))
		return
	}
	scope, err := requireTenantContext(c)
	if err != nil {
		protocolResponse(c, nil, aisvc.MediaError(400, "AI_TENANT_REQUIRED"))
		return
	}
	if in != nil {
		limit := int64(128 << 10)
		if _, isTrial := in.(*aisvc.ImageTrial); isTrial {
			limit = protocol.MaxRequestBytes
		}
		reader := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
		reader.DisallowUnknownFields()
		err = reader.Decode(in)
		if err == nil {
			err = reader.Decode(new(any))
		} else {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
		}
		if !errors.Is(err, io.EOF) {
			var size *http.MaxBytesError
			if errors.As(err, &size) {
				protocolResponse(c, nil, aisvc.MediaError(413, "AI_INPUT_LIMIT_EXCEEDED"))
			} else {
				protocolResponse(c, nil, aisvc.MediaError(400, "AI_MODEL_CONFIGURATION_REQUEST_INVALID"))
			}
			return
		}
	}
	env = dbmodel.CanonicalAIEnvironment(c.Query("env"))
	if trial, isTrial := in.(*aisvc.ImageTrial); isTrial {
		env = dbmodel.CanonicalAIEnvironment(trial.Env)
		trial.Env = env
	}
	if env == "" {
		protocolResponse(c, nil, aisvc.MediaError(400, "AI_ENV_NOT_CONFIGURED"))
		return
	}
	return scope.UUID(), env, true
}

func (h *AgentSettingHandler) listProtocolConnections(c *gin.Context) {
	tenant, env, ok := protocolRequest(c, nil)
	if !ok {
		return
	}
	list, err := h.svc.Connections(c.Request.Context(), tenant, env, c.Query("provider"))
	if err != nil {
		protocolResponse(c, nil, err)
		return
	}
	targets, err := h.svc.QuotaTargets(c.Request.Context(), tenant, env)
	protocolResponse(c, gin.H{"quota_targets": targets, "connections": list, "templates": protocol.Templates(), "image_options": protocol.ImageOptions(), "connection_defaults": protocol.DefaultConnection("")}, err)
}

func (h *AgentSettingHandler) probeProtocolConnection(c *gin.Context) {
	var d agentsvc.ConnectionDraft
	tenant, env, ok := protocolRequest(c, &d)
	if !ok {
		return
	}
	result, err := h.svc.ProbeConnectionDraft(c.Request.Context(), tenant, env, d)
	h.emitAuditEvent(c, tenant, env, "ai.connection.probe", "", d.Provider, d.UUID, err == nil, dto.CodeOf(err))
	protocolResponse(c, result, err)
}
func (h *AgentSettingHandler) saveProtocolConnection(c *gin.Context) {
	var d agentsvc.ConnectionDraft
	tenant, env, ok := protocolRequest(c, &d)
	if !ok {
		return
	}
	result, err := h.svc.SaveConnection(c.Request.Context(), tenant, env, d)
	h.emitAuditEvent(c, tenant, env, "ai.connection.save", "", d.Provider, result.UUID, err == nil, dto.CodeOf(err))
	protocolResponse(c, result, err)
}
func (h *AgentSettingHandler) listProtocolBindings(c *gin.Context) {
	h.protocolWorkspace(c, false)
}
func (h *AgentSettingHandler) refreshProtocolBindings(c *gin.Context) {
	h.protocolWorkspace(c, true)
}
func (h *AgentSettingHandler) protocolWorkspace(c *gin.Context, refresh bool) {
	var scope agentsvc.BindingScope
	var body any
	if refresh {
		body = &scope
	} else {
		scope = agentsvc.BindingScope{Provider: c.Query("provider"), ConnectionUUID: c.Query("connection_uuid"), Modality: c.Query("modality"), App: c.Query("app")}
	}
	tenant, env, ok := protocolRequest(c, body)
	if !ok {
		return
	}
	result, err := h.svc.ConnectionCatalog(c.Request.Context(), tenant, env, scope, refresh)
	if refresh {
		h.emitAuditEvent(c, tenant, env, "ai.connection.refresh", contract.Modality(scope.Modality), scope.Provider, scope.ConnectionUUID, err == nil, dto.CodeOf(err))
	}
	if err != nil {
		protocolResponse(c, nil, err)
		return
	}
	verifications, err := h.aiSvc.BindingVerifications(c.Request.Context(), env, result.Bindings)
	protocolResponse(c, gin.H{"catalog": result, "verifications": verifications}, err)
}
func (h *AgentSettingHandler) checkProtocolBinding(c *gin.Context) {
	var in agentsvc.BindingInput
	tenant, env, ok := protocolRequest(c, &in)
	if !ok {
		return
	}
	result, err := h.svc.CheckBinding(c.Request.Context(), tenant, env, in)
	protocolResponse(c, result, err)
}
func (h *AgentSettingHandler) saveProtocolBinding(c *gin.Context) {
	var in agentsvc.BindingInput
	tenant, env, ok := protocolRequest(c, &in)
	if !ok {
		return
	}
	result, err := h.svc.SaveBinding(c.Request.Context(), tenant, env, in)
	h.emitAuditEvent(c, tenant, env, "ai.binding.save", contract.Modality(in.Modality), in.Provider, in.ConnectionUUID+"/"+in.Model, err == nil, dto.CodeOf(err))
	protocolResponse(c, result, err)
}
func (h *AgentSettingHandler) submitProtocolTrial(c *gin.Context) {
	var in aisvc.ImageTrial
	tenant, env, ok := protocolRequest(c, &in)
	if !ok {
		return
	}
	if h.media == nil {
		protocolResponse(c, nil, aisvc.MediaError(503, "AI_TASKBUS_UNAVAILABLE"))
		return
	}
	result, err := h.media.SubmitImageTrial(c.Request.Context(), in)
	h.emitAuditEvent(c, tenant, env, "ai.binding.trial", contract.ModImage, "", in.BindingUUID, err == nil, dto.CodeOf(err))
	protocolResponse(c, result, err)
}
