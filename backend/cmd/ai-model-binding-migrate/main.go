// Command ai-model-binding-migrate 把默认连接已有的在线图片画像转为显式绑定。
// 只使用已保存的连接、目录和注册表的精确预设，不触发网络探测或计费请求。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	am "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/database"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type selection struct {
	Tenant, Env, Provider, Model string
}
type report struct {
	Status    string          `json:"status"`
	ProfileID uint64          `json:"profile_id"`
	ModelKey  string          `json:"model_key"`
	Policy    protocol.Policy `json:"effective"`
	Plan      string          `json:"plan"`
	Binding   string          `json:"binding_uuid,omitempty"`
	Version   int64           `json:"version,omitempty"`
}

func main() {
	var sel selection
	path := flag.String("config", os.Getenv("POWERX_CONFIG"), "已安装实例配置")
	data := flag.String("data-dir", "/data", "实例数据挂载")
	flag.StringVar(&sel.Tenant, "tenant", "", "目标租户 UUID")
	flag.StringVar(&sel.Env, "env", "", "原画像所在环境")
	flag.StringVar(&sel.Provider, "provider", "", "原供应商")
	flag.StringVar(&sel.Model, "model", "", "完整上游型号")
	apply := flag.String("apply-plan", "", "仅填写预览返回的 SHA-256 时写入")
	flag.Parse()
	if flag.NArg() != 0 || sel.validate() != nil || (*apply != "" && len(*apply) != 64) {
		fail("AI_MIGRATION_ARGUMENTS_INVALID")
	}
	cfg, fingerprint, err := config.LoadForUpgrade(*path, *data)
	if err != nil {
		fail("AI_MIGRATION_CONFIG_UNAVAILABLE")
	}
	config.GlobalConfig = cfg
	cfg.Database.LogLevel = "silent"
	db, err := database.Connect(cfg.Database)
	if err != nil {
		fail("AI_MIGRATION_DATABASE_UNAVAILABLE")
	}
	reg := catalog.NewRegistry()
	if reg.LoadByConfig(catalog.CatalogConfig{Dirs: []string{"config/agents/providers.d"}, FailIfEmpty: true}, nil) != nil {
		fail("AI_MIGRATION_CATALOG_UNAVAILABLE")
	}
	catalog.GlobalAIRegister = reg
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	result, err := migrate(ctx, db, sel, fingerprint, *apply)
	if err != nil {
		code := dto.CodeOf(err)
		if code == "" {
			code = "AI_MIGRATION_REJECTED"
		}
		fail(code)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fail("AI_MIGRATION_REPORT_UNAVAILABLE")
	}
}
func fail(code string) { fmt.Fprintln(os.Stderr, code); os.Exit(1) }
func (s selection) validate() error {
	u, err := uuid.Parse(s.Tenant)
	if err != nil || u == uuid.Nil || u.String() != s.Tenant || s.Env == "" || s.Env != am.CanonicalAIEnvironment(s.Env) || s.Provider == "" || s.Model == "" {
		return errors.New("invalid scope")
	}
	return nil
}
func conflict(code string) error { return &dto.AppError{HTTPCode: 409, Code: code, Message: code} }

func migrate(ctx context.Context, db *gorm.DB, sel selection, fingerprint, expected string) (report, error) {
	var out report
	if sel.validate() != nil || fingerprint == "" {
		return out, conflict("AI_MIGRATION_SCOPE_INVALID")
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("tenant_uuid = ? AND env = ? AND modality = ? AND provider = ? AND model = ?", sel.Tenant, sel.Env, "image", sel.Provider, sel.Model)
		if expected != "" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var rows []am.AIModelProfile
		if err := q.Limit(2).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 || !slices.Contains(rows[0].Tags, catalog.OnlineUsageSelectedTag) {
			return conflict("AI_MIGRATION_PROFILE_NOT_SELECTED")
		}
		profile := rows[0]
		svc := agent.NewAgentSettingService(tx)
		scope := agent.BindingScope{Provider: sel.Provider, Modality: "image", ConnectionUUID: agent.PrimaryConnectionUUID(sel.Tenant, sel.Env, sel.Provider)}
		workspace, err := svc.ConnectionCatalog(ctx, sel.Tenant, sel.Env, scope, false)
		if err != nil {
			return err
		}
		var policy *protocol.Policy
		for _, model := range workspace.Models {
			if model.ID == sel.Model {
				policy = model.Preset
				break
			}
		}
		if policy == nil || policy.Protocol != protocol.Generate || policy.EditProtocol == "" {
			return conflict("AI_MIGRATION_PRESET_UNAVAILABLE")
		}
		manifest := catalog.GetGlobalAIRegister().ProtocolModel("image", sel.Provider, "", sel.Model)
		if manifest == nil {
			return conflict("AI_MIGRATION_PRESET_UNAVAILABLE")
		}
		in := agent.BindingInput{BindingScope: scope, ConnectionVersion: workspace.Connection.Version, Model: sel.Model, Enabled: true, Policy: *policy, Defaults: catalog.MediaDefaults(manifest, catalog.ImageGeneration, profile.Defaults)}
		checked, err := svc.CheckBinding(ctx, sel.Tenant, sel.Env, in)
		if err != nil {
			return err
		}
		if !checked.Discovered || checked.Effective.EditProtocol != in.Policy.EditProtocol {
			return conflict("AI_MIGRATION_PRESET_UNAVAILABLE")
		}
		out = report{Status: "preview", ProfileID: profile.ID, ModelKey: agent.ConnectionKey(sel.Provider, "", "", sel.Model), Policy: checked.Effective, Plan: protocol.Digest([]any{"ai-model-binding/v1", fingerprint, sel, profile.ID, profile.Defaults, checked.ConfigDigest})}
		if out.Plan == "" || (expected != "" && expected != out.Plan) {
			return conflict("AI_MIGRATION_PLAN_CHANGED")
		}
		for _, v := range workspace.Bindings {
			if v.Model != sel.Model {
				continue
			}
			actual := v.BindingInput
			actual.Version = 0
			if v.ReasonCode != "" || protocol.Digest(actual) != protocol.Digest(in) {
				return conflict("AI_MIGRATION_BINDING_EXISTS")
			}
			out.Status, out.Binding, out.Version = "unchanged", v.BindingUUID, v.Version
		}
		if expected != "" && out.Binding == "" {
			saved, err := svc.SaveBinding(ctx, sel.Tenant, sel.Env, in)
			if err != nil {
				return err
			}
			out.Binding, out.Version, out.Status = saved.BindingUUID, saved.Version, "created"
		}
		// 必须仍可通过原有非限定键唯一选中，不能替插件默选同名连接。
		resolved, _, err := svc.ExplicitModel(ctx, sel.Tenant, sel.Env, sel.Provider, "image", sel.Model)
		if err != nil {
			return err
		}
		if out.Binding != "" && (resolved == nil || resolved.Binding == nil || resolved.Binding.BindingUUID != out.Binding || resolved.ModelKey() != out.ModelKey) {
			return conflict("AI_MIGRATION_RESOLUTION_MISMATCH")
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: expected == ""})
	return out, err
}
