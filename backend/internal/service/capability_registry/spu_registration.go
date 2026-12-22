package capability_registry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	iam "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

// SPURegistration contains only the three pinned operations. The source is
// always the plugin manager's installed package, never an HTTP request path.
type SPURegistration struct {
	spec    spu.Profile
	root    string
	entries []catalogCapability
}

// ReviewSPURegistration reads a bounded index. No other descriptor in a
// multi-capability package can cause a publication, IAM grant or file read.
func ReviewSPURegistration(dir string) (*SPURegistration, error) {
	return ReviewSPUSkill(dir, spu.Skill, spu.Version)
}

// ReviewSPUSkill authenticates the complete installed set but only stages
// the requested three capabilities. It grants no rights to the other Skill.
func ReviewSPUSkill(dir, skill, version string) (*SPURegistration, error) {
	spec, ok := spu.ForSkill(skill, version)
	if !ok {
		return nil, spu.ErrUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, spu.ErrUnavailable
	}
	defer root.Close()
	const index = "plugin.d/capabilities.yaml"
	const limit = 1 << 20
	info, err := root.Lstat(index)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, spu.ErrUnavailable
	}
	f, err := root.Open(index)
	if err != nil {
		return nil, spu.ErrUnavailable
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	var manifest capabilityManifestCatalog
	if err != nil || len(raw) > limit || yaml.Unmarshal(raw, &manifest) != nil {
		return nil, spu.ErrUnavailable
	}
	assets, err := spu.VerifyPackage(dir, version)
	if err != nil {
		return nil, err
	}
	set := &SPURegistration{root: dir, spec: spec}
	seen := map[string]bool{}
	for _, item := range manifest.Capabilities.Provides {
		if _, known := spu.Lookup(item.ID); !known {
			continue
		}
		op, ok := spu.LookupAt(item.ID, version)
		if !ok {
			return nil, spu.ErrUnavailable
		}
		if seen[item.ID] || item.Version != spu.ContractVersion || item.Descriptor != op.Descriptor() ||
			item.Schemas.Input != op.Schema("input") || item.Schemas.Output != op.Schema("output") {
			return nil, spu.ErrUnavailable
		}
		seen[item.ID] = true
		entry, err := parseDescriptorCapability(assets[op.ID], item.Descriptor, item)
		if err != nil {
			return nil, spu.ErrUnavailable
		}
		projected, err := routingCatalogEntry(op, entry, assets[op.ID])
		if err != nil {
			return nil, err
		}
		if selected, _ := spu.ForOperation(item.ID, version); selected.Skill == spec.Skill {
			set.entries = append(set.entries, projected)
		}
	}
	if len(seen) != len(assets) || len(set.entries) != len(spec.Operations()) {
		return nil, spu.ErrUnavailable
	}
	return set, nil
}

// SPUPermission verifies the independent IAM declaration installed by the
// manifest hook. An older alias, a foreign owner or an API key cannot qualify.
func SPUPermission(ctx context.Context, db *gorm.DB, op spu.Operation) (uuid.UUID, error) {
	module, resource, action := op.IAM()
	var row iam.Permission
	var meta struct {
		Type        string          `json:"type"`
		Plugin      string          `json:"plugin_id"`
		Code        string          `json:"permission"`
		Independent bool            `json:"independent"`
		APIKey      bool            `json:"api_key_explicit"`
		Business    string          `json:"business_permission_code"`
		Roles       []string        `json:"default_role_grants"`
		Bindings    json.RawMessage `json:"protocol_bindings"`
	}
	want := []permissionProtocolBinding{{Channel: "rest", Method: "POST", Path: op.Path(), ActorContext: "service_actor", ResourceScope: "tenant"}}
	if db == nil || db.WithContext(ctx).Where("module = ? AND resource = ? AND action = ?", module, resource, action).Take(&row).Error != nil ||
		row.Status != iam.PermissionStatusActive || row.Source != "plugin:"+spu.Plugin || row.PermissionUUID == uuid.Nil ||
		row.AllowAPIKey || row.Effect != "allow" || json.Unmarshal(row.Meta, &meta) != nil || meta.Type != "api" ||
		!meta.Independent || meta.Plugin != spu.Plugin || meta.Code != op.LocalPermission || meta.APIKey || meta.Business != "" ||
		len(meta.Roles) != 0 || !spu.Match(meta.Bindings, want) {
		return uuid.Nil, spu.ErrUnavailable
	}
	return row.PermissionUUID, nil
}

// RegisterInitial runs inside the admission transaction, after a second
// review. A second tenant reuses the global records. A disabled registration
// must go through the normal change process and cannot be re-enabled here.
func (set *SPURegistration) RegisterInitial(ctx context.Context, tx *gorm.DB, tenant string) error {
	id, err := uuid.Parse(tenant)
	if err != nil || id == uuid.Nil || id.String() != tenant || tx == nil || set == nil || len(set.entries) != len(set.spec.Operations()) {
		return spu.ErrUnavailable
	}
	if _, transactional := tx.Statement.ConnPool.(gorm.TxCommitter); !transactional || reqctx.GetTenantUUID(ctx) != tenant ||
		!reqctx.IsRoot(ctx) || reqctx.GetSupportSessionID(ctx) != 0 || ServiceCredential(ctx) || reqctx.GetSubject(ctx) == "service_actor" ||
		reqctx.AuthenticatedAPIKeyHash(ctx) != "" {
		return spu.ErrUnavailable
	}
	worker := NewSyncWorker(SyncWorkerConfig{DB: tx, TenantUUID: tenant})
	plugin := pluginMetadata{ID: spu.Plugin, Version: set.spec.Version, Name: "PowerXECommerce"}
	for _, entry := range set.entries {
		op, ok := spu.LookupAt(entry.capabilityID(), set.spec.Version)
		if !ok || entry.routingProtocol == nil {
			return spu.ErrUnavailable
		}
		if _, err := SPUPermission(ctx, tx, op); err != nil {
			return err
		}
		var registration models.CapabilityRegistration
		lookup := tx.WithContext(ctx).Unscoped().Where("tenant_uuid = ? AND capability_id = ?", tenant, op.ID).
			Order("version DESC").Preload("Adapters").Take(&registration).Error
		prev, canUpgrade := spu.LookupAt(op.ID, spu.Version)
		canUpgrade = canUpgrade && set.spec.Version == spu.ListVersion
		if !errors.Is(lookup, gorm.ErrRecordNotFound) && (lookup != nil || !canUpgrade || !prev.Registered(registration, tenant, time.Now())) {
			return spu.ErrUnavailable
		}
		var record models.CapabilityRecord
		err := tx.WithContext(ctx).Unscoped().Where("capability_id = ?", op.ID).Take(&record).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound) && errors.Is(lookup, gorm.ErrRecordNotFound), err == nil && canUpgrade && prev.Matches(&record):
			if err := worker.syncCapability(ctx, set.root, set.root, plugin, entry, false); err != nil {
				return err
			}
		case err == nil && op.Matches(&record) && (errors.Is(lookup, gorm.ErrRecordNotFound) || registration.ContractRef != op.ToolVersion()):
			entry.Protocols = []models.ProtocolBinding{op.Protocol()}
			if err := worker.syncCapabilityRegistration(ctx, plugin.ID, op.ID, entry); err != nil {
				return err
			}
		default:
			return spu.ErrUnavailable
		}
	}
	return nil
}
