package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/persistence"
	agent "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/database"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	"gorm.io/gorm"
)

// 仅支持已核对过的两个后端版本，不扩大容器升级或开发专用 scope 的授权。
func nativeEnv(source string) string {
	switch source {
	case "2e5d4abe8fdf1514b73d91f42d11b5f6fa582b93":
		return "dev"
	case "076ccfa7c75b2d359b84e330d49c6b2c5d443de7":
		return "prod"
	}
	return ""
}

func nativeSource(source string) bool { return nativeEnv(source) != "" }

//go:embed native_upgrade.go
var nativeCode []byte

//go:embed agent_routing_scope.go
var routingCode []byte

func nativeRoutingStep() database.UpgradeStep {
	h := sha256.New()
	for _, data := range [][]byte{nativeCode, routingCode, upgradePayloads} {
		h.Write(data)
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	return database.UpgradeStep{ID: "20261229_native_routing_media_" + sum, Checksum: sum, Transactional: true, Recovery: "retry_after_new_plan", Apply: applyNativeRouting, Verify: verifyNativeRouting}
}

func nativePreflight(ctx context.Context, db *gorm.DB, source, fingerprint, expectedDB string) ([]database.UpgradeBlocker, string, error) {
	var actual string
	if err := db.WithContext(ctx).Raw("SELECT current_database()").Scan(&actual).Error; err != nil {
		return nil, "", err
	}
	if actual != expectedDB || coremodel.PowerXSchema != "public" || !nativeSource(source) {
		return []database.UpgradeBlocker{{Code: "UPGRADE_NATIVE_TARGET_MISMATCH", Message: "Native source or database does not match the confirmed target"}}, "", nil
	}
	blockers, snapshot, err := checkUpgradeBaseline(ctx, db, source, fingerprint, true)
	if err != nil || len(blockers) > 0 {
		return blockers, snapshot, err
	}
	journal := coremodel.PowerXSchema + ".database_migration_records"
	var completed bool
	if db.Migrator().HasTable(journal) {
		if err := db.Table(journal).Select("count(*) > 0").Where("migration_id = ?", nativeRoutingStep().ID).Scan(&completed).Error; err != nil {
			return nil, "", err
		}
	}
	if completed {
		if err := verifyNativeRouting(ctx, db); err != nil {
			blockers = append(blockers, database.UpgradeBlocker{Code: "UPGRADE_NATIVE_SCHEMA_DRIFT", Message: "Recorded native upgrade no longer matches the installed schema"})
		}
	} else if err := nativeEmptyBaseline(db.WithContext(ctx)); err != nil {
		blockers = append(blockers, database.UpgradeBlocker{Code: "UPGRADE_NATIVE_BASELINE_CHANGED", Message: "Approval and media task tables must exist and be empty"})
	}
	return blockers, snapshot, nil
}

func nativeEmptyBaseline(db *gorm.DB) error {
	for _, model := range []any{&agent.AgentCapabilityApproval{}, &ai.MediaTask{}} {
		var count int64
		if err := db.Unscoped().Model(model).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("UPGRADE_NATIVE_BASELINE_CHANGED")
		}
	}
	return nil
}

func applyNativeRouting(ctx context.Context, tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil || tx.Dialector.Name() != "postgres" || coremodel.PowerXSchema != "public" {
		return gorm.ErrInvalidTransaction
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return gorm.ErrInvalidTransaction
	}
	tx = tx.WithContext(ctx)
	for _, sql := range []string{"SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='10s'", "LOCK TABLE public.agent_capability_approvals, public.ai_media_tasks IN ACCESS EXCLUSIVE MODE NOWAIT"} {
		if err := tx.Exec(sql).Error; err != nil {
			return err
		}
	}
	if err := nativeEmptyBaseline(tx); err != nil {
		return err
	}
	if err := database.MigrateAgentRoutingTables(tx); err != nil {
		return err
	}
	if err := persistence.MigrateRoutingApprovalFields(tx); err != nil {
		return err
	}
	m := tx.Migrator()
	binding, media := &ai.ModelBinding{}, &ai.MediaTask{}
	if !m.HasTable(binding) {
		if err := m.CreateTable(binding); err != nil {
			return err
		}
	}
	for _, field := range []string{"BindingUUID", "ConfigDigest", "TrialKind", "ProtocolID", "ProviderLatencyMS"} {
		if !m.HasColumn(media, field) {
			if err := m.AddColumn(media, field); err != nil {
				return err
			}
		}
	}
	if !m.HasIndex(media, "idx_ai_media_trial") {
		if err := m.CreateIndex(media, "idx_ai_media_trial"); err != nil {
			return err
		}
	}
	return nativeEmptyBaseline(tx)
}

func verifyNativeRouting(ctx context.Context, db *gorm.DB) error {
	for _, model := range append(database.AgentRoutingModels(), &agent.AgentCapabilityApproval{}, &ai.ModelBinding{}, &ai.MediaTask{}) {
		if err := verifyRoutingModel(db.WithContext(ctx), model); err != nil {
			return err
		}
	}
	return nil
}
