package skills

import (
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/ArtisanCloud/PowerX/internal/app/shared"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/internal/server/agent"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/bootstrap"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger"
	"github.com/gin-gonic/gin"
)

// 调用者必须同时通过 Admin、Root 中间件及当前租户成员复核。
// 与插件注册同步分开，服务密钥不能以此发布路由。
func registerRoutingAdmission(group *gin.RouterGroup, deps *shared.Deps) {
	handler := func(c *gin.Context) {
		router, _ := agent.GetAgentManager().BusinessRouting()
		svc := bootstrap.StatusAdmission{DB: deps.DB, Media: deps.MediaMgr, Audit: deps.AuditSvc}
		if router != nil {
			svc.Registry = router.Registry()
		}
		serveRoutingAdmission(c, svc)
	}
	group.GET("/:skillId/routing-admission", handler)
	group.PUT("/:skillId/routing-admission", handler)
}

func serveRoutingAdmission(c *gin.Context, svc bootstrap.StatusAdmission) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	svc.SkillID = c.Param("skillId")
	if svc.SkillID != spu.Skill && svc.SkillID != spu.ListSkill {
		dto.ResponseError(c, http.StatusNotFound, "skill.routing_admission_unknown", nil)
		return
	}
	bad := func() { dto.ResponseError(c, http.StatusBadRequest, "skill.invalid_routing_review", nil) }
	var review bootstrap.StatusReview
	var err error
	switch c.Request.Method {
	case http.MethodGet:
		query, parseErr := url.ParseQuery(c.Request.URL.RawQuery)
		if parseErr != nil || len(query) != 1 || len(query["implementation_sha256"]) != 1 || c.Request.ContentLength != 0 {
			bad()
			return
		}
		review, err = svc.Preview(ctx, query.Get("implementation_sha256"))
	case http.MethodPut:
		var change bootstrap.StatusChange
		raw, readErr := io.ReadAll(io.LimitReader(c.Request.Body, 1025))
		if readErr != nil || c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" || len(raw) > 1024 ||
			utils.DecodeStrictJSON(raw, &change) != nil || !spu.Match(raw, change) || (change.Stage != "capabilities" && change.Stage != "definition" && change.Stage != "routing") {
			bad()
			return
		}
		review, err = svc.Apply(ctx, change)
		logger.InfoF(ctx, "skill.routing_admission trace_id=%s tenant=%s member=%s skill=%s stage=%s success=%t",
			reqctx.GetTraceID(ctx), reqctx.GetTenantUUID(ctx), reqctx.GetMemberUUID(ctx), svc.SkillID, change.Stage, err == nil)
	default:
		bad()
		return
	}
	switch {
	case errors.Is(err, routing.ErrDenied):
		dto.ResponseError(c, http.StatusForbidden, "skill.routing_admission_denied", nil)
	case errors.Is(err, routing.ErrConflict), errors.Is(err, routing.ErrRevision):
		dto.ResponseError(c, http.StatusConflict, "skill.routing_review_changed", nil)
	case errors.Is(err, routing.ErrDependency):
		dto.ResponseError(c, http.StatusConflict, "skill.routing_prerequisite_missing", nil)
	case err != nil:
		dto.ResponseError(c, http.StatusInternalServerError, "skill.routing_admission_failed", nil)
	default:
		dto.ResponseSuccess(c, review)
	}
}
