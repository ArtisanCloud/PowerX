package database

import (
	"encoding/json"
	"fmt"
	"strings"

	migration "github.com/ArtisanCloud/PowerX/pkg/corex/db/migration"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	modelAgent "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	modelAgentHub "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent_model_hub"
	modelAIMedia "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	modelAudit "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/audit"
	modelCapability "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability"
	modelCapabilityRegistry "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	modelCustomer "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/customer"
	modelDevHotload "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/dev_hotload"
	modelEventFabric "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/event_fabric"
	modelFlow "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/flow"
	modelIAM "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/iam"
	modelIntegrationGateway "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/integration_gateway"
	modelKnowledge "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/knowledge"
	mediaModel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/media"
	modelMetadata "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/metadata"
	modelNotification "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/notification"
	modelOps "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ops"
	modelPluginCompat "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_compat"
	modelPluginDebug "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_debug"
	modelPluginGovernance "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_governance"
	modelPluginInstall "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_install"
	modelPluginRelease "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_release"
	modelPluginSandbox "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/plugin_sandbox"
	modelRuntimeHost "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/runtime_host"
	modelRuntimeScheduler "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/runtime_scheduler"
	modelSetting "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	modelSkills "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	modelStorageGov "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/storage_governance"
	modelTenant "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/tenant"
	modelWorkflow "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/workflow"
	iamrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/iam"
	opsrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/ops"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/authorizationbaseline"
	modelForm "github.com/ArtisanCloud/PowerX/pkg/dynamic_form/persistence/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MigrateUpgradeJournal 只在显式 apply 取得全局锁后创建升级履历。
// 旧 IAM 成功记录原样保留，不推断或补记未执行的历史迁移。
func MigrateUpgradeJournal(db *gorm.DB) error {
	return db.AutoMigrate(&databaseMigrationRecord{}, &UpgradeRun{})
}

// Migrate 执行数据库迁移
func MigrateCoreModels(db *gorm.DB) (err error) {
	if err = ensurePostgresSchemas(db); err != nil {
		return err
	}

	if err = db.AutoMigrate(&modelAIMedia.MediaTask{}, &modelAIMedia.ModelBinding{}); err != nil {
		return err
	}
	if err = migratePluginInstallModels(db); err != nil {
		return err
	}

	if err = migration.EnsureAPIKeyProfileNamingMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMPermissionModuleRenameMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMPermissionKeyLengthMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMPermissionAllowAPIKeyMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMPermissionAPIKeyDefaultOpenMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureAPIKeyProfileOwnerMemberMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureSkillsInstallTaskTenantUUIDMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMTenantDomainBackfillMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMMemberUsernameScopeMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureAPIKeyProfileTenantScopedKeyMigration(db); err != nil {
		return err
	}
	if err = migration.EnsureIAMUserLastTenantUUIDMigration(db); err != nil {
		return err
	}
	if err = migration.EnsurePluginDebugHostPermissionPathMigration(db); err != nil {
		return err
	}

	if err = migrateCustomerModels(db); err != nil {
		return err
	}
	if err = migrateMetadataModels(db); err != nil {
		return err
	}
	if err = migrateRuntimeHostModels(db); err != nil {
		return err
	}
	if err = MigrateStorageGovernanceModels(db); err != nil {
		return err
	}

	// 迁移动态表单
	err = db.AutoMigrate(
		&modelForm.FormSchemaRecord{},
		&modelForm.FormSubmission{},
	)
	if err != nil {
		return err
	}

	// 迁移内置 Flow Agent 运行记录
	err = db.AutoMigrate(
		&modelFlow.AgentPlanRun{},
		&modelFlow.AgentTaskEvent{})
	if err != nil {
		return err
	}

	// 迁移IAM
	err = db.AutoMigrate(
		&modelTenant.Tenant{},
		&modelTenant.TenantKeyPair{},
		&modelIAM.User{},
		&modelIAM.Member{},
		&modelIAM.Credential{},
		&modelIAM.Role{},
		&legacyIAMPermission{},
		&legacyIAMRolePermission{},
		&modelIAM.RoleBinding{},
		&modelIAM.RefreshToken{},
		&legacyIAMDepartment{},
		&legacyIAMMemberDepartment{},
		&modelIAM.DepartmentClosure{},
		&modelIAM.Group{},
		&modelIAM.MemberAssignment{},
		&modelIAM.AuthorizationTracking{},
		&modelIAM.AuthorizationStream{},
		&modelIAM.AuthorizationSegment{},
		&modelIAM.Position{},
		&modelIAM.Team{},
		&modelIAM.APIKeyProfile{},
		&modelIAM.APIKeyProfilePermission{},
		&modelIAM.APIKey{},
		&modelIAM.RootSupportSession{},
		&modelIAM.RegistrationPolicy{},
		&modelIAM.RegistrationInviteBatch{},
		&modelIAM.RegistrationInviteCode{},
		&modelIAM.RegistrationRequest{},
		&modelIAM.RegistrationPolicyAuditEvent{},
	)
	if err != nil {
		return err
	}
	if err = migration.EnsureIAMMemberActiveDisplayNameUniqueMigration(db); err != nil {
		return err
	}
	if err = backfillIAMRoleUUID(db); err != nil {
		return err
	}
	if err = backfillIAMRelationshipUUIDs(db); err != nil {
		return err
	}
	if err = applyIAMPhase2UUIDMigration(db); err != nil {
		return err
	}
	if err = applyIAMPhase2UUIDIntegrityMigration(db); err != nil {
		return err
	}
	if err = ensureIAMUserPhoneIndex(db); err != nil {
		return err
	}
	if err = ensureIAMRoleBindingTenantMemberIndex(db); err != nil {
		return err
	}

	err = db.AutoMigrate(
		&modelSetting.SystemSetting{},
		&modelSetting.TenantSetting{},
		&modelSetting.DomainBinding{},
		&modelSetting.TLSCertRef{},
		&modelSetting.AuthProviderConfig{},
		&modelSetting.PluginInstanceConfig{},
		&modelSetting.PluginCapabilityApproval{},
		&modelSetting.PluginDrainJob{},
	)
	if err != nil {
		return err
	}
	if err = normalizePluginInstanceStatusAfterMigrate(db); err != nil {
		return err
	}

	if err = db.AutoMigrate(&mediaModel.MediaAsset{}, &mediaModel.MediaAssetVariant{}); err != nil {
		return err
	}
	if err = db.AutoMigrate(&modelNotification.Notification{}, &modelNotification.CreationReceipt{}); err != nil {
		return err
	}

	if err = migrateCapabilityModels(db); err != nil {
		return err
	}

	if err = migrateCapabilityRegistryModels(db); err != nil {
		return err
	}
	if err = migration.EnsureCapabilityRecordUUIDMigration(db); err != nil {
		return err
	}

	if err = migrateIntegrationGatewayModels(db); err != nil {
		return err
	}

	if err = migrateEventFabricModels(db); err != nil {
		return err
	}

	if err = migrateRuntimeSchedulerModels(db); err != nil {
		return err
	}

	if err = migrateWorkflowModels(db); err != nil {
		return err
	}
	if err = migration.EnsurePluginReleaseServiceActorMigration(db); err != nil {
		return err
	}

	if err = migratePluginReleaseModels(db); err != nil {
		return err
	}
	if err = migration.EnsurePluginReleaseCandidateUniqueIndex(db); err != nil {
		return err
	}

	if err = migrateDevHotloadModels(db); err != nil {
		return err
	}

	if err = migratePluginGovernanceModels(db); err != nil {
		return err
	}

	if err = migratePluginCompatModels(db); err != nil {
		return err
	}

	if err = migratePluginDebugModels(db); err != nil {
		return err
	}

	if err = migratePluginSandboxModels(db); err != nil {
		return err
	}

	if err = migrateKnowledgeModels(db); err != nil {
		return err
	}

	if err = migrateSkillsModels(db); err != nil {
		return err
	}

	if err = migrateOpsModels(db); err != nil {
		return err
	}

	if err = migrateAgentModelHubModels(db); err != nil {
		return err
	}
	if err = migrateAgentA2AModels(db); err != nil {
		return err
	}
	if err = db.AutoMigrate(AgentRoutingModels()...); err != nil {
		return err
	}
	if err = migrateAgentServiceSessionModels(db); err != nil {
		return err
	}

	if err = migration.CreatePluginReleaseStatusView(db); err != nil {
		return err
	}

	if err = migration.CreatePluginReleasePartitions(db); err != nil {
		return err
	}

	// 迁移审计
	err = db.AutoMigrate(
		&modelAudit.AuditEvent{},
	)
	if err != nil {
		return err
	}
	if err = EnsureCustomerMenuPermission(db); err != nil {
		return err
	}
	return authorizationbaseline.EnsureInitialized(db)
}

// MigrateNotificationReminderDependencies 仅补充直属上级列及通知创建凭据结构。
// 不对成员整表 AutoMigrate，不推测上级或补造历史回执；不兼容的既有结构明确失败。
// dev/test 限定入口复用迁移锁；事务保证任一步失败后不留下局部结构。
func MigrateNotificationReminderDependencies(db *gorm.DB) error {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return fmt.Errorf("notification reminder dependencies require PostgreSQL")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		member, receipt := &modelIAM.Member{}, &modelNotification.CreationReceipt{}
		migrator := tx.Migrator()
		if !migrator.HasTable(member) || !migrator.HasTable(&modelNotification.Notification{}) {
			return fmt.Errorf("notification reminder dependencies require existing member and notification tables")
		}
		if !migrator.HasColumn(member, "DirectManagerMemberUUID") {
			if err := migrator.AddColumn(member, "DirectManagerMemberUUID"); err != nil {
				return err
			}
		}
		if !migrator.HasIndex(member, "DirectManagerMemberUUID") {
			if err := migrator.CreateIndex(member, "DirectManagerMemberUUID"); err != nil {
				return err
			}
		}
		if !migrator.HasTable(receipt) {
			if err := migrator.CreateTable(receipt); err != nil {
				return err
			}
		}
		if !migrator.HasIndex(receipt, "ux_notification_creation_scope") {
			if err := migrator.CreateIndex(receipt, "ux_notification_creation_scope"); err != nil {
				return err
			}
		}
		// 核对类型及可空性，不通过改列或重建来掩盖不兼容的既有结构。
		for _, table := range []struct {
			name    string
			columns map[string]string
		}{
			{member.TableName(), map[string]string{"direct_manager_member_uuid": "uuid"}},
			{receipt.TableName(), map[string]string{
				"uuid": "uuid", "tenant_uuid": "uuid", "service_owner": "character varying(512)",
				"key_hash": "character(64)", "request_hash": "character(64)",
				"notification_uuid": "uuid", "response_json": "jsonb",
			}},
		} {
			var columns []struct {
				Name, Type string
				NotNull    bool
			}
			if err := tx.Raw(`SELECT attname AS name, format_type(atttypid,atttypmod) AS type, attnotnull AS not_null
				FROM pg_catalog.pg_attribute WHERE attrelid=to_regclass(?) AND attnum>0 AND NOT attisdropped`, table.name).Scan(&columns).Error; err != nil {
				return err
			}
			for _, column := range columns {
				want, required := table.columns[column.Name]
				if !required {
					continue
				}
				if column.Type != want || column.NotNull != (table.name == receipt.TableName()) {
					return fmt.Errorf("notification reminder column definition mismatch: %s.%s", table.name, column.Name)
				}
				delete(table.columns, column.Name)
			}
			if len(table.columns) != 0 {
				return fmt.Errorf("notification reminder required columns missing: %s", table.name)
			}
		}
		statement := &gorm.Statement{DB: tx}
		if err := statement.Parse(member); err != nil {
			return err
		}
		managerIndex := statement.Schema.LookIndex("DirectManagerMemberUUID")
		if managerIndex == nil {
			return fmt.Errorf("notification reminder manager index declaration missing")
		}
		for _, index := range []struct {
			table, name, columns string
			unique, primary      bool
		}{
			{member.TableName(), managerIndex.Name, "direct_manager_member_uuid", false, false},
			{receipt.TableName(), "ux_notification_creation_scope", "tenant_uuid,service_owner,key_hash", true, false},
			{receipt.TableName(), "", "uuid", true, true},
		} {
			var valid bool
			if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_index x
				JOIN pg_catalog.pg_class i ON i.oid=x.indexrelid JOIN pg_catalog.pg_am am ON am.oid=i.relam
				WHERE x.indrelid=to_regclass(?) AND (?='' OR i.relname=?) AND x.indisunique=? AND x.indisprimary=?
				AND x.indisvalid AND x.indisready AND x.indpred IS NULL AND x.indexprs IS NULL AND am.amname='btree'
				AND (SELECT string_agg(a.attname,',' ORDER BY k.ord) FROM unnest(x.indkey) WITH ORDINALITY k(attnum,ord)
				JOIN pg_catalog.pg_attribute a ON a.attrelid=x.indrelid AND a.attnum=k.attnum)=?)`,
				index.table, index.name, index.name, index.unique, index.primary, index.columns).Scan(&valid).Error; err != nil {
				return err
			}
			if !valid {
				return fmt.Errorf("notification reminder index definition mismatch: %s (%s)", index.table, index.columns)
			}
		}
		return nil
	})
}

// MigrateStorageGovernanceModels 复用完整迁移的注册；开发限定入口只迁移治理元数据表。
func MigrateStorageGovernanceModels(db *gorm.DB) error {
	if err := db.AutoMigrate(&modelStorageGov.ControlConfiguration{}, &modelStorageGov.ControlRevision{}, &modelStorageGov.Policy{}, &modelStorageGov.PolicyRevision{}, &modelStorageGov.Sample{}, &modelStorageGov.CleanupRun{}, &modelStorageGov.DatasetRegistration{}); err != nil {
		return err
	}
	return CheckStorageGovernanceSchema(db)
}

// MigrateCapabilityRetentionModels 只为既有调用审计表增加期限字段与索引。
// 不执行整表 AutoMigrate、旧记录分类/终态回填、seed 或其他能力注册表升级。
// 正式环境仍通过完整升级计划编排；限定入口仅供 dev/test 增量准备。
func MigrateCapabilityRetentionModels(db *gorm.DB) error {
	changes := []struct {
		model   any
		columns []string
		indexes []string
	}{
		{&modelCapabilityRegistry.InvocationTrace{}, []string{"RecordClass", "CompletedAt"}, []string{"idx_capability_trace_retention", "idx_capability_trace_publication"}},
		{&modelCapabilityRegistry.CapabilityEventPublication{}, []string{"RecordClass", "TerminalAt", "DeliveryReceipt"}, []string{"idx_capability_event_retention"}},
	}
	// 先验证全部来源，缺少任意旧表时不创建另一张表或悄悄扩展迁移范围。
	for _, change := range changes {
		if !db.Migrator().HasTable(change.model) {
			return fmt.Errorf("capability retention requires existing invocation audit tables; run the installation upgrade first")
		}
	}
	for _, change := range changes {
		for _, column := range change.columns {
			if !db.Migrator().HasColumn(change.model, column) {
				if err := db.Migrator().AddColumn(change.model, column); err != nil {
					return fmt.Errorf("add capability retention column %s: %w", column, err)
				}
			}
		}
		for _, index := range change.indexes {
			if !db.Migrator().HasIndex(change.model, index) {
				if err := db.Migrator().CreateIndex(change.model, index); err != nil {
					return fmt.Errorf("add capability retention index %s: %w", index, err)
				}
			}
		}
	}
	return nil
}

// MigrateSystemTableRetentionIndexes 只为两张既有观测表补固定索引；不建表、改列、回填、seed 或启用清理。
// 正式安装继续使用完整模型迁移；此函数供 dev/test 限定入口在主机迁移锁和事务内调用。
func MigrateSystemTableRetentionIndexes(db *gorm.DB) error {
	if db == nil || db.Dialector.Name() != "postgres" {
		return fmt.Errorf("system table retention indexes require PostgreSQL")
	}
	changes := []struct {
		model        any
		table, index string
		columns      []string
	}{
		{&modelCapabilityRegistry.HealthProbeResult{}, modelCapabilityRegistry.HealthProbeResult{}.TableName(), "idx_registry_probe_retention", []string{"probe_window_start", "adapter_id"}},
		{&modelCapabilityRegistry.DiscoveryCacheEntry{}, modelCapabilityRegistry.DiscoveryCacheEntry{}.TableName(), "idx_registry_discovery_expiry", []string{"expires_at"}},
	}
	// 全部来源先就绪，缺少任何表或字段时不能留下局部索引。
	for _, change := range changes {
		if !db.Migrator().HasTable(change.model) {
			return fmt.Errorf("system retention requires existing source tables")
		}
		for _, column := range change.columns {
			if !db.Migrator().HasColumn(change.model, column) {
				return fmt.Errorf("system retention requires existing source columns")
			}
		}
	}
	for _, change := range changes {
		if !db.Migrator().HasIndex(change.model, change.index) {
			if err := db.Migrator().CreateIndex(change.model, change.index); err != nil {
				return fmt.Errorf("create fixed retention index %s: %w", change.index, err)
			}
		}
		var valid bool
		// 同名错误索引不能冒充就绪；不自动删除、替换索引。
		err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_index x JOIN pg_catalog.pg_class i ON i.oid=x.indexrelid JOIN pg_catalog.pg_am am ON am.oid=i.relam
		 WHERE x.indrelid=to_regclass(?) AND i.relname=? AND x.indisvalid AND x.indisready AND NOT x.indisunique AND x.indpred IS NULL AND x.indexprs IS NULL AND am.amname='btree'
		 AND x.indnatts=? AND (SELECT string_agg(a.attname,',' ORDER BY k.ord) FROM unnest(x.indkey) WITH ORDINALITY k(attnum,ord) JOIN pg_catalog.pg_attribute a ON a.attrelid=x.indrelid AND a.attnum=k.attnum)=?)`, change.table, change.index, len(change.columns), strings.Join(change.columns, ",")).Scan(&valid).Error
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("fixed retention index definition mismatch: %s", change.index)
		}
	}
	return nil
}

// EnsureCustomerMenuPermission 增量登记客户菜单，不重置角色授权、管理员或安装状态。
func EnsureCustomerMenuPermission(db *gorm.DB) error {
	meta, _ := json.Marshal(map[string]any{"type": "menu", "module": "menu", "label": "客户管理", "title_i18n": map[string]string{"zh-CN": "客户管理", "en": "Customer management"}})
	return iamrepo.NewPermissionRepository(db).UpsertUpgradeCatalog(db.Statement.Context, []modelIAM.Permission{{Module: "menu", Resource: "customer", Action: "view", Source: "core", Effect: "allow", Status: modelIAM.PermissionStatusActive, AllowAPIKey: false, Description: "Allow viewing admin menu customer", Meta: meta}})
}

func migrateRuntimeHostModels(db *gorm.DB) error {
	return db.AutoMigrate(&modelRuntimeHost.Subject{}, &modelRuntimeHost.Task{}, &modelRuntimeHost.Operation{})
}

func migrateMetadataModels(db *gorm.DB) error {
	// Tag bindings used to be a pure composite-key association. It is now an
	// addressable tenant object, so backfill its stable public UUID before GORM
	// applies the non-null model constraint.
	if db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), "postgres") && db.Migrator().HasTable(&modelMetadata.TagBinding{}) {
		if err := db.Exec(`ALTER TABLE IF EXISTS "public"."metadata_tag_bindings" ADD COLUMN IF NOT EXISTS binding_uuid uuid`).Error; err != nil {
			return err
		}
		if err := db.Exec(`UPDATE "public"."metadata_tag_bindings" SET binding_uuid = gen_random_uuid() WHERE binding_uuid IS NULL`).Error; err != nil {
			return err
		}
	}
	if err := db.AutoMigrate(
		&modelMetadata.DictionaryNamespace{},
		&modelMetadata.DictionaryItem{},
		&modelMetadata.Taxonomy{},
		&modelMetadata.TaxonomyNode{},
		&modelMetadata.Tag{},
		&modelMetadata.TagBinding{},
		&modelMetadata.ResourceType{},
		&modelMetadata.Reference{},
	); err != nil {
		return err
	}
	if db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), "postgres") {
		return db.Exec(`ALTER TABLE "public"."metadata_tag_bindings" ALTER COLUMN binding_uuid SET NOT NULL`).Error
	}
	return nil
}

func backfillIAMRoleUUID(db *gorm.DB) error {
	if db == nil || db.Dialector == nil {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(db.Dialector.Name()), "postgres") {
		return nil
	}
	type roleRow struct {
		ID uint64 `gorm:"column:id"`
	}
	var rows []roleRow
	if err := db.Table((&modelIAM.Role{}).GetTableName(true)).
		Select("id").
		Where("uuid IS NULL OR uuid = ?", "00000000-0000-0000-0000-000000000000").
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if row.ID == 0 {
			continue
		}
		if err := db.Table((&modelIAM.Role{}).GetTableName(true)).
			Where("id = ?", row.ID).
			Update("uuid", uuid.New()).Error; err != nil {
			return err
		}
	}
	return nil
}

func backfillIAMRelationshipUUIDs(db *gorm.DB) error {
	if db == nil || db.Dialector == nil {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(db.Dialector.Name()), "postgres") {
		return nil
	}

	userTable := (&modelIAM.User{}).GetTableName(true)
	memberTable := (&modelIAM.Member{}).GetTableName(true)
	roleTable := (&modelIAM.Role{}).GetTableName(true)
	roleBindingTable := (&modelIAM.RoleBinding{}).GetTableName(true)

	if err := db.Exec(fmt.Sprintf(`
		UPDATE %s AS m
		SET user_uuid = u.uuid::text
		FROM %s AS u
		WHERE m.user_id = u.id
		  AND (m.user_uuid IS NULL OR m.user_uuid = '' OR m.user_uuid = '00000000-0000-0000-0000-000000000000')
	`, memberTable, userTable)).Error; err != nil {
		return err
	}

	if err := db.Exec(fmt.Sprintf(`
		UPDATE %s AS rb
		SET role_uuid = r.uuid::text
		FROM %s AS r
		WHERE rb.role_id = r.id
		  AND (rb.role_uuid IS NULL OR rb.role_uuid = '' OR rb.role_uuid = '00000000-0000-0000-0000-000000000000')
	`, roleBindingTable, roleTable)).Error; err != nil {
		return err
	}

	if err := db.Exec(fmt.Sprintf(`
		UPDATE %s AS rb
		SET subject_uuid = m.uuid::text
		FROM %s AS m
		WHERE rb.subject_type = ?
		  AND rb.subject_id = m.id
		  AND rb.tenant_uuid = m.tenant_uuid
		  AND (rb.subject_uuid IS NULL OR rb.subject_uuid = '' OR rb.subject_uuid = '00000000-0000-0000-0000-000000000000')
	`, roleBindingTable, memberTable), modelIAM.SubMember).Error; err != nil {
		return err
	}

	var missingMemberUserUUID int64
	if err := db.Raw(fmt.Sprintf(`
		SELECT COUNT(1)
		FROM %s
		WHERE user_id > 0
		  AND (user_uuid IS NULL OR user_uuid = '' OR user_uuid = '00000000-0000-0000-0000-000000000000')
	`, memberTable)).Scan(&missingMemberUserUUID).Error; err != nil {
		return err
	}
	if missingMemberUserUUID > 0 {
		return fmt.Errorf("iam_member has %d row(s) without resolvable user_uuid", missingMemberUserUUID)
	}

	var missingRoleBindingRoleUUID int64
	if err := db.Raw(fmt.Sprintf(`
		SELECT COUNT(1)
		FROM %s
		WHERE role_id > 0
		  AND (role_uuid IS NULL OR role_uuid = '' OR role_uuid = '00000000-0000-0000-0000-000000000000')
	`, roleBindingTable)).Scan(&missingRoleBindingRoleUUID).Error; err != nil {
		return err
	}
	if missingRoleBindingRoleUUID > 0 {
		return fmt.Errorf("iam_role_binding has %d row(s) without resolvable role_uuid", missingRoleBindingRoleUUID)
	}

	var missingRoleBindingSubjectUUID int64
	if err := db.Raw(fmt.Sprintf(`
		SELECT COUNT(1)
		FROM %s
		WHERE subject_type = ?
		  AND subject_id > 0
		  AND (subject_uuid IS NULL OR subject_uuid = '' OR subject_uuid = '00000000-0000-0000-0000-000000000000')
	`, roleBindingTable), modelIAM.SubMember).Scan(&missingRoleBindingSubjectUUID).Error; err != nil {
		return err
	}
	if missingRoleBindingSubjectUUID > 0 {
		return fmt.Errorf("iam_role_binding has %d member binding row(s) without resolvable subject_uuid", missingRoleBindingSubjectUUID)
	}

	return nil
}

func ensurePostgresSchemas(db *gorm.DB) error {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return nil
	}

	// 历史模型和 SQL 同时依赖 public，且部分模型支持可配置 schema。
	for _, schemaName := range []string{"public", strings.TrimSpace(coremodel.PowerXSchema)} {
		schemaName = strings.TrimSpace(schemaName)
		if schemaName == "" {
			continue
		}
		if err := db.Exec(fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS %s`, quotePostgresIdentifier(schemaName))).Error; err != nil {
			return err
		}
	}
	return nil
}

func quotePostgresIdentifier(name string) string {
	escaped := strings.ReplaceAll(name, `"`, `""`)
	return `"` + escaped + `"`
}

func normalizePluginInstanceStatusAfterMigrate(db *gorm.DB) error {
	table := (&modelSetting.PluginInstanceConfig{}).TableName()
	if !db.Migrator().HasTable(&modelSetting.PluginInstanceConfig{}) {
		return nil
	}
	if !db.Migrator().HasColumn(&modelSetting.PluginInstanceConfig{}, "status") {
		return nil
	}
	if err := db.Exec(
		fmt.Sprintf("UPDATE %s SET status = ? WHERE enabled = ? AND (status IS NULL OR status = '' OR status = ?)", table),
		modelSetting.PluginInstanceStatusDisabled,
		false,
		modelSetting.PluginInstanceStatusEnabled,
	).Error; err != nil {
		return err
	}
	return db.Exec(
		fmt.Sprintf("UPDATE %s SET status = ? WHERE enabled = ? AND (status IS NULL OR status = '')", table),
		modelSetting.PluginInstanceStatusEnabled,
		true,
	).Error
}

func migrateCapabilityModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelCapability.CapabilityContract{},
		&modelCapability.CapabilityIOSchema{},
		&modelCapability.CapabilityVersionPolicy{},
		&modelCapability.CapabilityTransportProfile{},
		&modelCapability.CapabilityErrorTaxonomy{},
		&modelCapability.CapabilityContractErrorTaxonomy{},
	)
}

func migrateCustomerModels(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&modelCustomer.Account{},
		&modelCustomer.AuthIdentity{},
		&modelCustomer.TenantMembership{},
		&modelCustomer.MiniAppEntry{},
		&modelCustomer.Session{},
		&modelCustomer.LoginEvent{},
		&modelCustomer.Contact{},
		&modelCustomer.ContactIdentity{},
		&modelCustomer.AccountImport{},
		&modelCustomer.ClientApplication{},
		&modelCustomer.ClientAppBinding{},
	); err != nil {
		return err
	}
	return ensureCustomerContactIdentityDictionaryIndex(db)
}

func ensureCustomerContactIdentityDictionaryIndex(db *gorm.DB) error {
	const indexName = "uk_customer_contact_identity_subject_v2"
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	var row struct{ Definition string }
	err := db.Raw(`SELECT indexdef AS definition FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'customer_contact_identities' AND indexname = ?`, indexName).Scan(&row).Error
	if err != nil {
		return err
	}
	if !strings.Contains(row.Definition, "(tenant_uuid, channel_dictionary_item_uuid, external_subject)") {
		if err := db.Exec("DROP INDEX IF EXISTS " + indexName).Error; err != nil {
			return err
		}
		if err := db.Migrator().CreateIndex(&modelCustomer.ContactIdentity{}, indexName); err != nil {
			return fmt.Errorf("create contact identity dictionary unique index: %w", err)
		}
	}
	// The predecessor index enforces the retired free-text channel, and must
	// not remain the source of truth after the dictionary UUID contract ships.
	if err := db.Exec("DROP INDEX IF EXISTS uk_customer_contact_identity_subject").Error; err != nil {
		return err
	}
	var pendingMappings int64
	if err := db.Model(&modelCustomer.ContactIdentity{}).Where("channel_dictionary_item_uuid IS NULL").Count(&pendingMappings).Error; err != nil {
		return err
	}
	if pendingMappings > 0 {
		return fmt.Errorf("customer contact identity channel migration required: %d rows need explicit channel_dictionary_item_uuid mapping", pendingMappings)
	}
	if err := db.Exec("ALTER TABLE customer_contact_identities ALTER COLUMN channel_dictionary_item_uuid SET NOT NULL").Error; err != nil {
		return fmt.Errorf("enforce contact identity channel dictionary item: %w", err)
	}
	if db.Migrator().HasColumn(&modelCustomer.ContactIdentity{}, "channel") {
		if err := db.Migrator().DropColumn(&modelCustomer.ContactIdentity{}, "channel"); err != nil {
			return fmt.Errorf("drop retired contact identity channel column: %w", err)
		}
	}
	return nil
}

func migrateCapabilityRegistryModels(db *gorm.DB) error {
	// HealthProbeResult / DiscoveryCacheEntry 的固定清理索引集中由下方 AutoMigrate 挂载；
	// 运行时只检查索引，不自动 DDL，也不因升级而启用删除策略。
	// trace_id 是一条分布式链路的关联键；同一链路可包含多个 capability invocation。
	// 旧索引错误地把 trace_id 当成调用记录唯一键，必须在 AutoMigrate 前显式移除。
	if db.Migrator().HasIndex(&modelCapabilityRegistry.InvocationTrace{}, "uk_capability_invocation_trace") {
		if err := db.Migrator().DropIndex(&modelCapabilityRegistry.InvocationTrace{}, "uk_capability_invocation_trace"); err != nil {
			return err
		}
	}
	return db.AutoMigrate(
		&modelCapabilityRegistry.CapabilityRegistration{},
		&modelCapabilityRegistry.AdapterEndpoint{},
		&modelCapabilityRegistry.RoutingPolicy{},
		&modelCapabilityRegistry.FallbackPlan{},
		&modelCapabilityRegistry.HealthProbeResult{},
		&modelCapabilityRegistry.DiscoveryCacheEntry{},
		&modelCapabilityRegistry.CapabilityRecord{},
		&modelCapabilityRegistry.WorkflowTemplateRef{},
		&modelCapabilityRegistry.WorkflowTemplateApproval{},
		&modelCapabilityRegistry.CapabilitySyncJob{},
		&modelCapabilityRegistry.InvocationTrace{},
		&modelCapabilityRegistry.CapabilityEventPublication{},
	)
}

func migrateIntegrationGatewayModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelIntegrationGateway.IntegrationRoute{},
		&modelIntegrationGateway.IntegrationRouteVersion{},
		&modelIntegrationGateway.IntegrationInvocationLog{},
		&modelIntegrationGateway.IntegrationEventPublication{},
		&modelIntegrationGateway.IntegrationGatewayAPIKey{},
		&modelIntegrationGateway.IntegrationGatewayAPIKeyPermission{},
		&modelIntegrationGateway.IntegrationGatewayAPIKeyAuditLog{},
	)
}

// AgentRoutingModels 为全量迁移和开发环境的限定迁移提供相同的业务分发表清单。
func AgentRoutingModels() []any {
	return []any{
		&modelAgent.RoutingRevision{}, &modelAgent.RoutingBinding{}, &modelAgent.RoutingOverride{},
		&modelAgent.RoutingPlan{}, &modelAgent.RoutingTask{}, &modelAgent.RoutingOperation{}, &modelAgent.RoutingEvent{},
	}
}

// MigrateAgentRoutingTables 仅在调用方事务内创建缺失的路由表。既有表只核对，不改列、不重建。
func MigrateAgentRoutingTables(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil {
		return gorm.ErrInvalidTransaction
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return gorm.ErrInvalidTransaction
	}
	m := tx.Migrator()
	for _, model := range AgentRoutingModels() {
		if !m.HasTable(model) {
			if err := m.CreateTable(model); err != nil {
				return err
			}
		}
	}
	return nil
}

func migrateAgentServiceSessionModels(db *gorm.DB) error {
	return db.AutoMigrate(&modelAgent.ServiceSession{}, &modelAgent.ServiceMessage{}, &modelAgent.ServiceInvocation{}, &modelAgent.AdminRunAdmission{}, &modelAgent.EvidenceSnapshot{})
}

func migrateAgentA2AModels(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("agent a2a database is required")
	}
	// team_name was incorrectly used as both a mutable display label and a
	// machine key. Rename it once, then make names explicitly localized.
	if !db.Migrator().HasColumn(&modelAgent.AgentTeam{}, "team_key") && db.Migrator().HasColumn(&modelAgent.AgentTeam{}, "team_name") {
		if err := db.Migrator().RenameColumn(&modelAgent.AgentTeam{}, "team_name", "team_key"); err != nil {
			return fmt.Errorf("rename agent team_name to team_key: %w", err)
		}
	}
	if err := db.AutoMigrate(
		&modelAgent.AgentTeam{},
		&modelAgent.AgentTeamMember{},
		&modelAgent.AgentHandoffTask{},
		&modelAgent.AgentSharedContextRef{},
	); err != nil {
		return err
	}
	var teams []modelAgent.AgentTeam
	if err := db.Where("display_name_i18n IS NULL OR display_name_i18n = ?", "{}").Find(&teams).Error; err != nil {
		return fmt.Errorf("load agent teams for display-name migration: %w", err)
	}
	for _, team := range teams {
		displayNames, err := json.Marshal(map[string]string{"zh-CN": team.TeamKey, "en-US": team.TeamKey, "ja": team.TeamKey, "ko": team.TeamKey})
		if err != nil {
			return fmt.Errorf("encode agent team display-name migration: %w", err)
		}
		if err = db.Model(&modelAgent.AgentTeam{}).Where("id = ?", team.ID).Update("display_name_i18n", displayNames).Error; err != nil {
			return fmt.Errorf("backfill agent team display-name: %w", err)
		}
	}
	return nil
}

// MigrateBackupPolicyControlModels 为既有备份表集中挂载版本及删除意图增量，不回填或启用历史配置。
func MigrateBackupPolicyControlModels(db *gorm.DB) error {
	return db.AutoMigrate(&modelOps.BackupPolicy{}, &modelOps.BackupJob{}, &modelOps.BackupArtifact{})
}

// MigrateBackupCleanupRetentionModels is optional operational audit; never part of storage admission readiness.
func MigrateBackupCleanupRetentionModels(db *gorm.DB) error {
	if e := db.AutoMigrate(&modelOps.BackupCleanupRetention{}); e != nil {
		return e
	}
	if !opsrepo.NewBackupCleanupRetentionRepository(db).Ready(db.Statement.Context) {
		return fmt.Errorf("backup retention receipt schema or request uniqueness not ready")
	}
	return nil
}

// MigrateBackupCleanupResolutionModels 仅准备新的人工处置审计，不改变配置或业务准入。
func MigrateBackupCleanupResolutionModels(db *gorm.DB) error {
	if e := db.AutoMigrate(&modelOps.BackupCleanupResolution{}); e != nil {
		return e
	}
	if !opsrepo.NewBackupCleanupResolutionRepository(db).Ready(db.Statement.Context) {
		return fmt.Errorf("backup cleanup resolution schema or request uniqueness not ready")
	}
	return nil
}

func migrateOpsModels(db *gorm.DB) error {
	if err := MigrateBackupCleanupResolutionModels(db); err != nil {
		return err
	}
	if err := MigrateBackupCleanupRetentionModels(db); err != nil {
		return err
	}
	if err := MigrateBackupPolicyControlModels(db); err != nil {
		return err
	}
	return db.AutoMigrate(
		&modelOps.DeployReleaseRecord{},
		&modelOps.PluginLifecycleAudit{},
		&modelOps.BackupAlert{},
		&modelOps.RestoreDrillRecord{},
		&modelOps.ApprovalPolicyProfile{},
		&modelOps.MigrationRunbookRecord{},
	)
}

// MigrateTaskHistoryIdempotency 仅为既有历史表补充可空幂等列与唯一索引。
// 不回填旧幂等键、不重建表、不删除历史；校验失败时回滚本次增量。
func MigrateTaskHistoryIdempotency(db *gorm.DB) error {
	if db == nil {
		return &TaskHistorySchemaError{Reason: "database_unavailable"}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		model := &modelEventFabric.TaskHistory{}
		if !tx.Migrator().HasTable(model) {
			return &TaskHistorySchemaError{Reason: "history_table_missing"}
		}
		if !tx.Migrator().HasColumn(model, "IdempotencyKey") {
			if err := tx.Migrator().AddColumn(model, "IdempotencyKey"); err != nil {
				return err
			}
		}
		if !tx.Migrator().HasIndex(model, taskHistoryIdempotencyIndex) {
			if err := tx.Migrator().CreateIndex(model, taskHistoryIdempotencyIndex); err != nil {
				return err
			}
		}
		return CheckTaskHistorySchema(tx)
	})
}

func migrateEventFabricModels(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&modelEventFabric.TopicDefinition{},
		&modelEventFabric.AclBinding{},
		&modelEventFabric.TopicManifestBinding{},
		&modelEventFabric.AclManifestBinding{},
		&modelEventFabric.TaskHistory{},
		&modelEventFabric.ScheduledTask{},
		&modelEventFabric.ScheduledTaskRun{},
		&modelEventFabric.AuthorizationCapability{},
		&modelEventFabric.AuthorizationGrantTemplate{},
		&modelEventFabric.AuthorizationGrant{},
		&modelEventFabric.AuthorizationGrantCapability{},
		&modelEventFabric.AuthorizationGrantCondition{},
		&modelEventFabric.AuthorizationApprovalTicket{},
	); err != nil {
		return err
	}
	if err := MigrateTaskHistoryIdempotency(db); err != nil {
		return err
	}

	if err := migration.CreateEventDeliveryTables(db); err != nil {
		return err
	}
	if err := MigrateEventServiceDeliveryIdentity(db); err != nil {
		return err
	}
	if err := migration.CreateEventReplayTables(db); err != nil {
		return err
	}
	if err := migration.CreateEventAuthorizationTables(db); err != nil {
		return err
	}
	return migration.EnsureEventTopicsGovernanceMigration(db)
}

// MigrateEventServiceDeliveryIdentity 只补齐既有投递表的领取主体字段，不回填身份或修改旧投递状态。
func MigrateEventServiceDeliveryIdentity(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&modelEventFabric.DeliveryAttempt{}) {
		return fmt.Errorf("EVENT_FABRIC_SCHEMA_NOT_READY: delivery table missing")
	}
	if !db.Migrator().HasColumn(&modelEventFabric.DeliveryAttempt{}, "ClaimedBy") {
		if err := db.Migrator().AddColumn(&modelEventFabric.DeliveryAttempt{}, "ClaimedBy"); err != nil {
			return err
		}
	}
	return CheckEventServiceDeliverySchema(db)
}

// CheckEventServiceDeliverySchema 是只读预检，不在运行请求中修复结构。
func CheckEventServiceDeliverySchema(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasColumn(&modelEventFabric.DeliveryAttempt{}, "ClaimedBy") {
		return fmt.Errorf("EVENT_FABRIC_SCHEMA_NOT_READY: run database migrate -scope event-fabric-service-identity on dev/test, or formal upgrade on installed environments")
	}
	return nil
}

// MigrateSchedulerTaskDispatch adds only durable scheduler delivery columns.
// Existing runs and business state are retained without replay or backfill.
func MigrateSchedulerTaskDispatch(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("SCHEDULER_DATABASE_UNAVAILABLE")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		model := &modelRuntimeScheduler.SchedulerJobRun{}
		if !tx.Migrator().HasTable(model) {
			return fmt.Errorf("SCHEDULER_RUN_TABLE_MISSING")
		}
		for _, name := range []string{"DispatchPayloadJSON", "DispatchAttempts", "NextDispatchAt"} {
			if !tx.Migrator().HasColumn(model, name) {
				if err := tx.Migrator().AddColumn(model, name); err != nil {
					return err
				}
			}
		}
		if !tx.Migrator().HasIndex(model, "idx_scheduler_run_dispatch") {
			return tx.Migrator().CreateIndex(model, "idx_scheduler_run_dispatch")
		}
		return nil
	})
}

func migrateRuntimeSchedulerModels(db *gorm.DB) error {
	if err := db.AutoMigrate(&modelRuntimeScheduler.SchedulerJob{}, &modelRuntimeScheduler.SchedulerJobRun{}); err != nil {
		return err
	}
	// 先建立活跃名称唯一索引，再解除旧全量索引；墓碑不会阻止同名重建。
	if db.Migrator().HasIndex(&modelRuntimeScheduler.SchedulerJob{}, "uk_scheduler_job_owner_name") {
		if err := db.Migrator().DropIndex(&modelRuntimeScheduler.SchedulerJob{}, "uk_scheduler_job_owner_name"); err != nil {
			return err
		}
	}
	return db.Model(&modelRuntimeScheduler.SchedulerJob{}).Where("revision IS NULL OR revision < 1").Update("revision", 1).Error
}

func migrateWorkflowModels(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&modelWorkflow.WorkflowDefinition{},
		&modelWorkflow.WorkflowInstance{},
		&modelWorkflow.WorkflowStepRecord{},
		&modelWorkflow.WorkflowStepCompensation{},
		&modelWorkflow.AgentAssignment{},
		&modelWorkflow.WorkflowEvent{},
		&modelWorkflow.HumanReviewTask{},
		&modelWorkflow.WorkflowPackSeedRecord{},
		&modelWorkflow.WorkflowPackInstallation{},
	); err != nil {
		return err
	}
	if err := migration.EnsureWorkflowDefinitionPackColumnsMigration(db); err != nil {
		return err
	}
	return ensureWorkflowPackInstallationBackfill(db)
}

func ensureWorkflowPackInstallationBackfill(db *gorm.DB) error {
	var records []modelWorkflow.WorkflowPackSeedRecord
	if err := db.
		Order("tenant_uuid ASC, workflow_key ASC, version DESC, id DESC").
		Find(&records).Error; err != nil {
		return fmt.Errorf("list workflow pack seed records for installation backfill failed: %w", err)
	}
	latestByKey := make(map[string]modelWorkflow.WorkflowPackSeedRecord, len(records))
	for _, record := range records {
		tenantUUID := strings.ToLower(strings.TrimSpace(record.TenantUUID))
		if tenantUUID == "" {
			return fmt.Errorf("workflow_pack_seed_records contains tenantless record workflow_key=%s uuid=%s; remove or migrate it before enabling workflow pack installation state", record.WorkflowKey, record.UUID)
		}
		workflowKey := strings.TrimSpace(record.WorkflowKey)
		if workflowKey == "" {
			return fmt.Errorf("workflow_pack_seed_records contains empty workflow_key uuid=%s", record.UUID)
		}
		key := tenantUUID + "\x00" + workflowKey
		if _, ok := latestByKey[key]; ok {
			continue
		}
		latestByKey[key] = record
	}
	for _, record := range latestByKey {
		seededAt := record.SeededAt
		installation := modelWorkflow.WorkflowPackInstallation{
			TenantUUID:        strings.ToLower(strings.TrimSpace(record.TenantUUID)),
			WorkflowKey:       strings.TrimSpace(record.WorkflowKey),
			Version:           record.Version,
			Checksum:          record.Checksum,
			Status:            modelWorkflow.WorkflowPackInstallationStatusEnabled,
			DefinitionUUID:    record.DefinitionUUID,
			DefinitionVersion: record.DefinitionVersion,
			Source:            record.Source,
			InstalledAt:       &seededAt,
			LastSeededAt:      &seededAt,
			LastAction:        "backfill",
		}
		if err := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_uuid"},
				{Name: "workflow_key"},
			},
			DoNothing: true,
		}).Create(&installation).Error; err != nil {
			return fmt.Errorf("backfill workflow pack installation tenant_uuid=%s workflow_key=%s failed: %w", installation.TenantUUID, installation.WorkflowKey, err)
		}
	}
	return nil
}

func migrateKnowledgeModels(db *gorm.DB) error {
	if err := db.AutoMigrate(
		&modelKnowledge.KnowledgeSpace{},
		&modelKnowledge.KnowledgeVectorIndex{},
		&modelKnowledge.PolicyTemplateVersion{},
		&modelKnowledge.IngestionProfileVersion{},
		&modelKnowledge.IndexProfileVersion{},
		&modelKnowledge.RAGProfileVersion{},
		&modelKnowledge.CorpusCheckJob{},
		&modelKnowledge.SourceCredential{},
		&modelKnowledge.SourceConnectorInstance{},
		&modelKnowledge.SpaceSyncJob{},
		&modelKnowledge.IngestionJob{},
		&modelKnowledge.ArtifactBundle{},
		&modelKnowledge.FusionStrategyVersion{},
		&modelKnowledge.FeedbackCase{},
		&modelKnowledge.IAMSyncTask{},
		&modelKnowledge.AuditTrailEntry{},
		&modelKnowledge.DeltaJob{},
		&modelKnowledge.DecayTask{},
		&modelKnowledge.TenantReleasePolicy{},
		&modelKnowledge.TenantReleaseBatch{},
		&modelKnowledge.TenantDocument{},
		&modelKnowledge.IndexJob{},
		&modelKnowledge.HostDocumentChunk{},
		&modelKnowledge.SemanticEmbeddingProfile{},
		&modelKnowledge.SemanticSpaceBinding{},
	); err != nil {
		return err
	}
	if err := backfillKnowledgePolicyUUIDs(db); err != nil {
		return err
	}
	// 旧已成功索引迁移为 active 指针，后续待执行任务不能覆盖它。
	return db.Model(&modelKnowledge.TenantDocument{}).Where("active_index_job_uuid IS NULL AND index_status = ? AND index_job_uuid IN (?)", "indexed", db.Model(&modelKnowledge.IndexJob{}).Select("uuid").Where("status = ?", "succeeded")).Update("active_index_job_uuid", gorm.Expr("index_job_uuid")).Error
}

func backfillKnowledgePolicyUUIDs(db *gorm.DB) error {
	// Stable public references are allocated once, including archived templates.
	var rows []modelKnowledge.PolicyTemplateVersion
	if err := db.Unscoped().Where("uuid IS NULL OR uuid = ?", uuid.Nil).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if err := db.Unscoped().Model(&modelKnowledge.PolicyTemplateVersion{}).Where("id = ? AND (uuid IS NULL OR uuid = ?)", row.ID, uuid.Nil).Update("uuid", uuid.New()).Error; err != nil {
			return err
		}
	}
	return nil
}

func migratePluginReleaseModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelPluginRelease.PluginReleaseCandidate{},
		&modelPluginRelease.ReleasePlan{},
		&modelPluginRelease.CanaryDeploymentRecord{},
		&modelPluginRelease.OfflineDistributionPackage{},
		&modelPluginRelease.SigningKey{},
		&modelPluginRelease.MarketplaceListing{},
		&modelPluginRelease.LocalInstallSession{},
		&modelPluginRelease.PluginImportRun{},
	)
}

func ensureIAMUserPhoneIndex(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	table := (&modelIAM.User{}).TableName()
	if err := db.Exec(`DROP INDEX IF EXISTS uk_user_phone`).Error; err != nil {
		return fmt.Errorf("drop legacy iam user phone index: %w", err)
	}
	if db.Dialector != nil && db.Dialector.Name() == "postgres" {
		if parts := strings.Split(strings.TrimSpace(table), "."); len(parts) == 2 {
			schema := strings.Trim(parts[0], `"`)
			if schema != "" {
				stmt := fmt.Sprintf(`DROP INDEX IF EXISTS "%s".uk_user_phone`, schema)
				if err := db.Exec(stmt).Error; err != nil {
					return fmt.Errorf("drop schema legacy iam user phone index: %w", err)
				}
			}
		}
		stmt := fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS idx_iam_user_phone_nonempty ON %s (phone) WHERE phone IS NOT NULL AND btrim(phone) <> ''`, table)
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("create iam user phone nonempty index: %w", err)
		}
		return nil
	}
	sqliteTable := table
	if parts := strings.Split(strings.TrimSpace(table), "."); len(parts) == 2 {
		sqliteTable = parts[1]
	}
	stmt := fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS idx_iam_user_phone_nonempty ON %s (phone) WHERE phone IS NOT NULL AND trim(phone) <> ''`, sqliteTable)
	if err := db.Exec(stmt).Error; err != nil {
		return fmt.Errorf("create iam user phone nonempty index: %w", err)
	}
	return nil
}

func ensureIAMRoleBindingTenantMemberIndex(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	table := (&modelIAM.RoleBinding{}).TableName()
	indexName := "idx_iam_role_binding_member_tenant_role"
	if db.Dialector != nil && db.Dialector.Name() == "postgres" {
		if err := ensureNoDuplicateIAMRoleBindingTenantMembers(db, table, true); err != nil {
			return err
		}
		stmt := fmt.Sprintf(
			`CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (tenant_uuid, subject_type, subject_uuid, role_uuid, data_scope) WHERE subject_type = 'MEMBER' AND data_scope = 'TENANT' AND role_uuid IS NOT NULL AND btrim(role_uuid) <> '' AND subject_uuid IS NOT NULL AND btrim(subject_uuid) <> ''`,
			indexName,
			table,
		)
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("create iam role binding tenant member index: %w", err)
		}
		return nil
	}
	sqliteTable := table
	if parts := strings.Split(strings.TrimSpace(table), "."); len(parts) == 2 {
		sqliteTable = parts[1]
	}
	if err := ensureNoDuplicateIAMRoleBindingTenantMembers(db, sqliteTable, false); err != nil {
		return err
	}
	stmt := fmt.Sprintf(
		`CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (tenant_uuid, subject_type, subject_uuid, role_uuid, data_scope) WHERE subject_type = 'MEMBER' AND data_scope = 'TENANT' AND role_uuid IS NOT NULL AND trim(role_uuid) <> '' AND subject_uuid IS NOT NULL AND trim(subject_uuid) <> ''`,
		indexName,
		sqliteTable,
	)
	if err := db.Exec(stmt).Error; err != nil {
		return fmt.Errorf("create iam role binding tenant member index: %w", err)
	}
	return nil
}

type iamRoleBindingDuplicateGroup struct {
	TenantUUID     string
	SubjectUUID    string
	RoleUUID       string
	DataScope      string
	DuplicateCount int64
	RowIDs         string
}

func ensureNoDuplicateIAMRoleBindingTenantMembers(db *gorm.DB, table string, postgres bool) error {
	trimFunc := "trim"
	rowIDsExpr := "group_concat(CAST(id AS TEXT), ',')"
	if postgres {
		trimFunc = "btrim"
		rowIDsExpr = "string_agg(id::text, ',' ORDER BY id)"
	}
	filter := fmt.Sprintf(
		`subject_type = 'MEMBER' AND data_scope = 'TENANT' AND role_uuid IS NOT NULL AND %s(role_uuid) <> '' AND subject_uuid IS NOT NULL AND %s(subject_uuid) <> ''`,
		trimFunc,
		trimFunc,
	)
	groupSQL := fmt.Sprintf(`
		SELECT tenant_uuid, subject_uuid, role_uuid, data_scope, COUNT(*) AS duplicate_count, %s AS row_ids
		FROM %s
		WHERE %s
		GROUP BY tenant_uuid, subject_uuid, role_uuid, data_scope
		HAVING COUNT(*) > 1
	`, rowIDsExpr, table, filter)

	var duplicateGroups int64
	if err := db.Raw(fmt.Sprintf(`SELECT COUNT(1) FROM (%s) AS duplicate_role_bindings`, groupSQL)).Scan(&duplicateGroups).Error; err != nil {
		return err
	}
	if duplicateGroups == 0 {
		return nil
	}

	var samples []iamRoleBindingDuplicateGroup
	if err := db.Raw(groupSQL + ` ORDER BY duplicate_count DESC, tenant_uuid, subject_uuid, role_uuid LIMIT 5`).Scan(&samples).Error; err != nil {
		return err
	}
	return fmt.Errorf(
		"iam_role_binding.duplicate_member_tenant_role_bindings: duplicate_groups=%d samples=%s",
		duplicateGroups,
		formatIAMRoleBindingDuplicateSamples(samples),
	)
}

func formatIAMRoleBindingDuplicateSamples(samples []iamRoleBindingDuplicateGroup) string {
	if len(samples) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(samples))
	for _, sample := range samples {
		parts = append(parts, fmt.Sprintf(
			"{tenant_uuid=%s subject_uuid=%s role_uuid=%s data_scope=%s duplicate_count=%d row_ids=%s}",
			sample.TenantUUID,
			sample.SubjectUUID,
			sample.RoleUUID,
			sample.DataScope,
			sample.DuplicateCount,
			sample.RowIDs,
		))
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func migrateDevHotloadModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelDevHotload.DevHotloadSession{},
		&modelDevHotload.DevHotloadSessionEvent{},
	)
}

func migratePluginGovernanceModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelPluginGovernance.VersionGovernanceReport{},
	)
}

func migratePluginCompatModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelPluginCompat.CompatException{},
	)
}

func migratePluginDebugModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelPluginDebug.DiagnosticReport{},
	)
}

func migratePluginSandboxModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelPluginSandbox.SandboxValidationRun{},
	)
}

func migrateAgentModelHubModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelAgentHub.ProviderProfile{},
		&modelAgentHub.RoutingPolicy{},
		&modelAgentHub.ConnectorInstance{},
		&modelAgentHub.CostQuotaLedger{},
	)
}

func migrateSkillsModels(db *gorm.DB) error {
	return db.AutoMigrate(
		&modelSkills.SkillPackageSource{},
		&modelSkills.SkillDefinitionDraft{},
		&modelSkills.SkillDefinitionRevision{},
		&modelSkills.SkillRegistryRecord{},
		&modelSkills.OfficialSkillCatalogEntry{},
		&modelSkills.SkillCapabilityBinding{},
		&modelSkills.SkillExecutionTrace{},
		&modelSkills.SkillLifecycleAudit{},
		&modelSkills.SkillInstallTask{},
	)
}

// MigrateCustomerClientAppModels 仅准备租户客户端应用及 Provider 连接表。
func MigrateCustomerClientAppModels(db *gorm.DB) error {
	return db.AutoMigrate(&modelCustomer.ClientApplication{}, &modelCustomer.ClientAppBinding{})
}

// migratePluginInstallModels only adds the durable installation intent schema;
// no historical installation, authorization or business repair runs here.
func migratePluginInstallModels(db *gorm.DB) error {
	return db.AutoMigrate(&modelPluginInstall.Installation{})
}
