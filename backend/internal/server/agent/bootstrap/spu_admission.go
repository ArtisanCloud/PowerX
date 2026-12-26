package bootstrap

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	contract "github.com/ArtisanCloud/PowerX/internal/contract/capability"
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	media "github.com/ArtisanCloud/PowerX/internal/infra/media/driver"
	mediamgr "github.com/ArtisanCloud/PowerX/internal/infra/media/manager"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	capability "github.com/ArtisanCloud/PowerX/internal/service/capability"
	catalog "github.com/ArtisanCloud/PowerX/internal/service/capability_registry"
	"github.com/ArtisanCloud/PowerX/internal/service/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/audit"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	reg "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	install "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// StatusAdmission 仅接入 Core 已审核的版本。没有授予权限、修改 Agent、
// 上传路由或指定任意路径的入口。仅允许从已审核的 0.4.15 单件合同升级。
type StatusAdmission struct {
	SkillID  string
	DB       *gorm.DB
	Registry *routing.Registry
	Media    *mediamgr.MediaManager
	Audit    audit.Service
}

// StatusReview 供管理员核对首次接入所涉及的对象与当前阶段。
type StatusReview struct {
	Stage          string               `json:"stage"`
	Tenant         string               `json:"tenant_uuid"`
	Env            string               `json:"env"`
	Installation   uuid.UUID            `json:"installation_uuid"`
	Revision       string               `json:"installed_revision"`
	Plugin         string               `json:"plugin_id"`
	Version        string               `json:"version"`
	Implementation string               `json:"implementation_sha256"`
	Skill          string               `json:"skill_id"`
	Checksum       string               `json:"skill_checksum"`
	Definition     string               `json:"definition_revision_uuid,omitempty"`
	AgentKey       string               `json:"agent_key"`
	Agent          string               `json:"agent_uuid,omitempty"`
	Capabilities   map[string]uuid.UUID `json:"capabilities"`
	Permissions    []string             `json:"required_permissions"`
	Generation     uint64               `json:"generation"`
	RouteDigest    string               `json:"route_digest,omitempty"`
	RouteRevision  string               `json:"routing_revision_uuid,omitempty"`
	Review         string               `json:"review_sha256"`
}

// StatusChange 只接受管理员刚核对的阶段及摘要，不接受业务载荷。
type StatusChange struct {
	Stage          string `json:"stage"`
	Implementation string `json:"implementation_sha256"`
	Review         string `json:"review_sha256"`
}

type statusPlan struct {
	StatusReview
	spec        spu.Profile
	root        string
	previous    *skillmodel.SkillDefinitionDraft
	publication *routing.SPUPublication
	scope       routing.Scope
	source      routing.Source
	catalog     *catalog.SPURegistration
	member      string
	files       map[string][]byte
	manifest    map[string]any
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || value != strings.ToLower(value) || len(value) != 71 {
		return false
	}
	_, err := hex.DecodeString(value[7:])
	return err == nil
}

// Preview 不创建合同、制品、权限、Skill、Agent 或路由记录。
func (s StatusAdmission) Preview(ctx context.Context, implementation string) (StatusReview, error) {
	plan, err := s.plan(ctx, implementation)
	if err != nil {
		return StatusReview{}, err
	}
	return plan.StatusReview, nil
}

func (s StatusAdmission) plan(ctx context.Context, image string) (*statusPlan, error) {
	member, err := statusMember(ctx, s.DB, true)
	if err != nil {
		return nil, routing.ErrDenied
	}
	if !validDigest(image) || s.Registry == nil || s.Media == nil {
		return nil, routing.ErrDependency
	}
	tenant := reqctx.GetTenantUUID(ctx)
	db := s.DB.WithContext(ctx)
	skillID := s.SkillID
	if skillID == "" {
		skillID = spu.Skill
	}
	p := &statusPlan{StatusReview: StatusReview{Tenant: tenant, Env: reqctx.GetEnv(ctx), Implementation: image,
		Plugin: spu.Plugin, Skill: skillID, AgentKey: spu.AgentKey,
		Capabilities: make(map[string]uuid.UUID)}, member: member.UUID.String()}
	p.scope = routing.Scope{Tenant: uuid.MustParse(tenant), Env: p.Env}
	plugin, err := (routingDirectory{}).active(ctx, db, p.scope, spu.Plugin)
	spec, known := spu.ForSkill(p.Skill, plugin.Version)
	var installed install.Installation
	if err != nil || !known || plugin.Version == spu.ListVersion && image != spu.ListImage || !plugin.Runtime.PinExecutable || plugin.Endpoints.HTTPBasePath != spu.HTTPBase ||
		db.Select("uuid", "version", "installed_revision").Where("tenant_uuid = ? AND plugin_id = ? AND status = ?", tenant, spu.Plugin, "succeeded").
			Order("id DESC").Take(&installed).Error != nil || installed.UUID == uuid.Nil ||
		installed.Version != spec.Version || installed.InstalledRevision != plugin.Revision {
		return nil, routing.ErrDependency
	}
	p.spec, p.Version, p.Checksum, p.root = spec, spec.Version, spec.Checksum(), plugin.Paths.Root
	runtime, ok := plugin_mgr.CurrentPluginManager().(plugin_mgr.PinnedHTTPRuntime)
	if !ok {
		return nil, routing.ErrDependency
	}
	proof, err := runtime.PinHTTP(ctx, spu.Plugin, spec.Version, image)
	if err != nil || proof.Generation == "" || proof.ImplementationSHA256 != image || proof.PluginID != spu.Plugin || proof.Version != spec.Version {
		return nil, routing.ErrDependency
	}
	p.Installation, p.Revision = installed.UUID, installed.InstalledRevision
	p.source = routing.Source{Kind: "plugin", Namespace: spu.Plugin, ID: p.Installation}
	p.catalog, err = catalog.ReviewSPUSkill(plugin.Paths.Root, p.Skill, p.Version)
	if err != nil {
		return nil, routing.ErrDependency
	}
	p.files, err = spec.ReviewedSkillFiles(plugin.Paths.Root)
	if err != nil {
		return nil, routing.ErrDependency
	}
	record, err := skillrepo.NewSkillRegistryRepository(db).GetLatestPublished(ctx, spec.Skill)
	if err != nil || record.UUID == uuid.Nil || record.Source != skillmodel.SkillSourcePlugin || record.PublishedAt == nil ||
		record.PublishedAt.After(time.Now()) || !record.IsLatestPublished || !spec.RegistryManifest(record.Version, record.BundleURI, record.Checksum, record.ManifestJSON) ||
		json.Unmarshal(record.ManifestJSON, &p.manifest) != nil {
		return nil, routing.ErrDependency
	}
	pins := []any{p.member, member.UserUUID, plugin.ActivationID, proof.Generation, record.UUID, record.Checksum}
	registered, upgrades := 0, 0
	for _, op := range spec.Operations() {
		permission, err := catalog.SPUPermission(ctx, db, op)
		if err != nil {
			return nil, routing.ErrDependency
		}
		p.Permissions = append(p.Permissions, op.Permission())
		pins = append(pins, permission)
		var cap reg.CapabilityRecord
		var registration reg.CapabilityRegistration
		capErr := db.Unscoped().Where("capability_id = ?", op.ID).Take(&cap).Error
		regErr := db.Unscoped().Where("tenant_uuid = ? AND capability_id = ?", tenant, op.ID).
			Order("version DESC").Preload("Adapters").Take(&registration).Error
		if errors.Is(capErr, gorm.ErrRecordNotFound) && errors.Is(regErr, gorm.ErrRecordNotFound) {
			continue
		}
		if capErr != nil {
			return nil, routing.ErrConflict
		}
		if !op.Matches(&cap) {
			previous, ok := spu.LookupAt(op.ID, spu.Version)
			if p.Version != spu.ListVersion || !ok || !previous.Matches(&cap) || regErr != nil {
				return nil, routing.ErrConflict
			}
			upgrades++
			op = previous
		}
		hash, err := catalog.RoutingBindingDigest(&cap)
		if err != nil {
			return nil, routing.ErrDependency
		}
		p.Capabilities[op.ID] = cap.UUID
		pins = append(pins, hash)
		if errors.Is(regErr, gorm.ErrRecordNotFound) {
			continue
		}
		if regErr != nil || !op.Registered(registration, tenant, time.Now()) {
			return nil, routing.ErrConflict
		}
		pins = append(pins, registration.ID, registration.Version, registration.Adapters[0].ID)
		registered++
	}
	switch {
	case upgrades > 0 && upgrades != len(spec.Operations()):
		return nil, routing.ErrConflict
	case upgrades == len(spec.Operations()), registered == 0 && (len(p.Capabilities) == 0 || len(p.Capabilities) == len(spec.Operations())):
		p.Stage = "capabilities"
	case registered == len(spec.Operations()):
		if err := s.stage(ctx, db, p); err != nil {
			return nil, err
		}
	default:
		return nil, routing.ErrConflict
	}
	raw, err := json.Marshal(append(pins, p.StatusReview))
	if err != nil {
		return nil, routing.ErrDependency
	}
	p.Review = "sha256:" + spu.Digest(raw)
	return p, nil
}

func (s StatusAdmission) stage(ctx context.Context, db *gorm.DB, p *statusPlan) error {
	defs := skillrepo.NewSkillDefinitionRepository(db)
	draft, err := defs.GetDraftBySkillID(ctx, p.Tenant, p.Skill)
	if errors.Is(err, skillrepo.ErrSkillDefinitionDraftNotFound) {
		var count int64
		if err := db.Model(&capmodel.CapabilityContract{}).Where("tenant_uuid = ? AND capability_key = ? AND version = ?",
			p.Tenant, p.spec.Read, p.spec.Operations()[2].ToolVersion()).Count(&count).Error; err != nil || count != 0 {
			return routing.ErrConflict
		}
		p.Stage = "definition"
		return nil
	}
	if err != nil || draft.Status != skillmodel.SkillDefinitionDraftStatusPublished {
		return routing.ErrConflict
	}
	rev, err := defs.GetCurrentRevision(ctx, p.Tenant, draft.UUID.String())
	if err != nil || draft.CurrentRevisionUUID != rev.UUID.String() || rev.Status != skillmodel.SkillDefinitionRevisionStatusPublished {
		return routing.ErrConflict
	}
	tool, err := spu.ParseDefinition(rev.DefinitionJSON)
	if err != nil || tool.ToolKey != p.spec.Read || tool.Binding.CapabilityUUID != p.Capabilities[p.spec.Read].String() {
		return routing.ErrConflict
	}
	source, err := defs.GetPackageSource(ctx, p.Tenant, draft.PackageSourceUUID)
	if err != nil || source.SourceKind != skillmodel.SkillPackageSourceExternalImport ||
		source.Checksum != rev.PublishedChecksum || source.ArtifactURI != rev.PublishedArtifactURI {
		return routing.ErrConflict
	}
	if p.Version == spu.ListVersion && p.Skill == spu.Skill && tool.Binding.ProviderVersion == spu.Version &&
		rev.PublishedChecksum == spu.SkillChecksum {
		p.previous, p.Stage, p.Definition = draft, "definition", rev.UUID.String()
		return nil
	}
	if tool.Binding.ProviderVersion != p.Version || tool.Binding.ImplementationSHA256 != p.Implementation || rev.PublishedChecksum != p.Checksum {
		return routing.ErrConflict
	}
	uri, err := s.skillObject(ctx, p, false)
	if err != nil || uri != rev.PublishedArtifactURI {
		return routing.ErrDependency
	}
	p.Definition = rev.UUID.String()
	p.Stage = "agent_binding"
	var matches []agentmodel.Agent
	if err := db.Where("tenant_uuid = ? AND env = ? AND key = ?", p.Tenant, p.Env, spu.AgentKey).Limit(2).Find(&matches).Error; err != nil {
		return routing.ErrDependency
	}
	if len(matches) == 0 {
		return nil
	}
	ag := &matches[0]
	if len(matches) != 1 || !ag.ManagedByPlugin || ag.OwnerPluginID == nil || *ag.OwnerPluginID != spu.Plugin ||
		ag.OwnerTenantUUID == nil || *ag.OwnerTenantUUID != p.Tenant || ag.UUID == uuid.Nil {
		return routing.ErrConflict
	}
	p.scope.Agent, p.Agent = ag.UUID, ag.UUID.String()
	if ag.Status != agentmodel.AgentStatusActive {
		return nil
	}
	if _, err := skills.CheckSPUSkill(ctx, db, ag, p.spec); err != nil {
		return nil
	}
	var active routing.Activation
	if p.Version == spu.ListVersion {
		status, _ := spu.ForSkill(spu.Skill, p.Version)
		list, _ := spu.ForSkill(spu.ListSkill, p.Version)
		other := list
		if p.Skill == spu.ListSkill {
			other = status
		}
		if _, err := skills.CheckSPUSkill(ctx, db, ag, other); err != nil {
			return nil
		}
		files, err := other.ReviewedSkillFiles(p.root)
		if err != nil {
			return routing.ErrDependency
		}
		p.files[other.RoutingPath()] = files[other.RoutingPath()]
		p.publication, err = s.Registry.ReviewSPUPublication(ctx, p.scope, p.source, p.files[status.RoutingPath()], p.files[list.RoutingPath()])
		if err != nil {
			return err
		}
		active = p.publication.Activation
	} else {
		active, err = s.Registry.ReviewInitialPublication(ctx, p.scope, p.source, p.files[p.spec.RoutingPath()])
		if err != nil {
			return err
		}
	}
	p.Stage, p.Generation, p.RouteDigest = "routing", active.Generation, active.Digest
	if active.Revision != uuid.Nil {
		p.Stage, p.RouteRevision = "active", active.Revision.String()
	}
	return nil
}

// Apply 在每次变更前重新计算计划。重试、切换身份和服务更新都不能复用旧预览。
func (s StatusAdmission) Apply(ctx context.Context, change StatusChange) (StatusReview, error) {
	p, err := s.plan(ctx, change.Implementation)
	if err != nil {
		return StatusReview{}, err
	}
	if p.Stage != change.Stage || p.Review != change.Review {
		return StatusReview{}, routing.ErrConflict
	}
	switch change.Stage {
	case "capabilities":
		err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current := s
			current.DB = tx
			fresh, err := current.plan(ctx, change.Implementation)
			if err != nil {
				return err
			}
			if fresh.Stage != change.Stage || fresh.Review != change.Review {
				return routing.ErrConflict
			}
			if err := fresh.catalog.RegisterInitial(ctx, tx, fresh.Tenant); err != nil {
				return err
			}
			next, err := current.plan(ctx, change.Implementation)
			if err != nil {
				return err
			}
			if next.Stage != "definition" || next.Installation != fresh.Installation || next.Revision != fresh.Revision {
				return routing.ErrConflict
			}
			return nil
		}, &sql.TxOptions{Isolation: sql.LevelSerializable})
		if err != nil {
			return StatusReview{}, err
		}
	case "definition":
		uri, err := s.skillObject(ctx, p, true)
		if err != nil {
			return StatusReview{}, err
		}
		svc := capability.NewContractService(s.DB, contract.NewValidator(contract.ValidatorOptions{}), s.Audit)
		err = svc.PublishSPU(ctx, p.Skill, p.Version, func(tx *gorm.DB, published *capability.Contract) error {
			return p.publishSkill(ctx, tx, published.ContractUUID, uri)
		})
		if err != nil {
			return StatusReview{}, err
		}
	case "routing":
		var result routing.Activation
		if p.publication != nil {
			result, err = s.Registry.PublishSPU(ctx, p.publication)
		} else {
			result, err = s.Registry.Publish(ctx, p.scope, p.source, p.Generation, p.files[p.spec.RoutingPath()])
		}
		if err != nil {
			return StatusReview{}, err
		}
		if result.Disabled || result.Digest != p.RouteDigest {
			return StatusReview{}, routing.ErrConflict
		}
	default:
		return StatusReview{}, routing.ErrDenied
	}
	return s.Preview(ctx, change.Implementation)
}

func (p *statusPlan) publishSkill(ctx context.Context, tx *gorm.DB, contractID, uri string) error {
	svc := skills.NewDefinitionService(skillrepo.NewSkillDefinitionRepository(tx), skills.NewRuntimeDependencyService(tx).ForAgentBinding(tx))
	title, _ := p.manifest["title"].(string)
	description, _ := p.manifest["description"].(string)
	source, err := svc.CreatePackageSource(ctx, skills.CreatePackageSourceInput{
		TenantUUID: p.Tenant, SourceKind: skillmodel.SkillPackageSourceExternalImport, ArtifactURI: uri, SourceRef: p.Revision,
		Checksum: p.Checksum, ContentType: "text/markdown", CreatedByMemberUUID: p.member,
		StandardManifest: map[string]any{"name": title, "description": description},
	})
	if err != nil {
		return err
	}
	draft := p.previous
	if draft != nil {
		err = skillrepo.NewSkillDefinitionRepository(tx).ChangePublishedSource(ctx, draft, source)
	} else {
		draft, _, err = svc.CreateDraft(ctx, skills.CreateDefinitionDraftInput{
			TenantUUID: p.Tenant, AuthorMemberUUID: p.member, PackageSourceUUID: source.UUID.String(), SourceKind: source.SourceKind,
			SkillID: p.Skill, DisplayNameI18n: map[string]string{"zh-CN": title}, DescriptionI18n: map[string]string{"zh-CN": description},
			InitialDraftStatus: skillmodel.SkillDefinitionDraftStatusInstructionOnly,
			Definition:         map[string]any{"schema": skills.SkillDefinitionSchemaV2, "executor": map[string]any{"type": "instruction_only"}},
		})
	}
	if err != nil {
		return err
	}
	definition := spu.Definition(p.spec.Tool(p.Capabilities[p.spec.Read].String(), contractID, p.Implementation))
	_, _, err = svc.AppendRevision(ctx, p.Tenant, draft.UUID.String(), p.member, definition, "绑定已审核的电商只读路由", "")
	if err != nil {
		return err
	}
	_, _, err = svc.PublishCurrentRevision(ctx, skills.PublishDefinitionInput{TenantUUID: p.Tenant, UpdatedByMemberUUID: p.member,
		DraftUUID: draft.UUID.String(), ArtifactURI: source.ArtifactURI, Checksum: p.Checksum})
	return err
}

// 按内容寻址。仅在明确提交时允许写入，失败重试复用同一对象，不能覆盖冲突内容。
func (s StatusAdmission) skillObject(ctx context.Context, p *statusPlan, create bool) (string, error) {
	name, err := s.Media.DefaultDriver()
	if err != nil {
		return "", routing.ErrDependency
	}
	key := "skill-packages/" + p.Tenant + "/" + p.Skill + "/" + p.spec.SkillSHA256 + "/SKILL.md"
	uri, bucket := "local://"+key, ""
	switch name {
	case "local":
	case "s3":
		if config.GlobalConfig == nil || config.GlobalConfig.Storage.S3.Bucket == "" {
			return "", routing.ErrDependency
		}
		bucket = config.GlobalConfig.Storage.S3.Bucket
		uri = "s3://" + bucket + "/" + key
	default:
		return "", routing.ErrDependency
	}
	expected := p.files[p.spec.Path+"SKILL.md"]
	input := media.GetObjectInput{Bucket: bucket, ObjectKey: key}
	obj, err := s.Media.Get(ctx, name, input)
	if create && errors.Is(err, media.ErrNotFound) {
		_, err = s.Media.Put(ctx, name, media.PutObjectInput{Bucket: bucket, ObjectKey: key, Body: bytes.NewReader(expected),
			Size: int64(len(expected)), ContentType: "text/markdown", Overwrite: false})
		if err != nil && !errors.Is(err, media.ErrConflict) {
			return "", routing.ErrDependency
		}
		obj, err = s.Media.Get(ctx, name, input)
	}
	if err != nil || obj == nil || obj.Body == nil {
		return "", routing.ErrDependency
	}
	defer obj.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(obj.Body, int64(len(expected)+1)))
	if err != nil || !bytes.Equal(raw, expected) {
		return "", routing.ErrDependency
	}
	return uri, nil
}
