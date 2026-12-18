package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ArtisanCloud/PowerX/config"
	"github.com/ArtisanCloud/PowerX/internal/server/agent/persistence"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/database"
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"gorm.io/gorm"
)

const agentRoutingScope = "agent-business-routing"

type routingMigrationOptions struct {
	database, schema     string
	approvals            int64
	commit, rollbackOnly bool
}

func (o routingMigrationOptions) validate(command, scope string) error {
	if scope != agentRoutingScope {
		if o.rollbackOnly || o.approvals != -1 {
			return errors.New("业务分发演练与行数参数只适用于 -scope agent-business-routing")
		}
		return validateMigrationScope(command, scope)
	}
	if command != "migrate" {
		return errors.New("agent-business-routing 仅支持 migrate")
	}
	if o.commit == o.rollbackOnly || o.approvals < 0 || strings.TrimSpace(o.database) == "" ||
		o.schema == "" || o.schema != coremodel.PowerXSchema {
		return errors.New("业务分发迁移须提供 -confirm-database、-confirm-schema、-confirm-approval-rows，并且只选 -rollback-only 或 -confirm 之一")
	}
	return nil
}

// 仅在 dev/test 显式调用。沿用项目迁移锁，不进入安装包的全量升级和 seed。
func runRoutingMigration(ctx context.Context, db *gorm.DB, cfg *config.Config, o routingMigrationOptions) error {
	if err := o.validate("migrate", agentRoutingScope); err != nil {
		return err
	}
	if cfg == nil || (cfg.Deployment.Env != "dev" && cfg.Deployment.Env != "test") {
		return errors.New("业务分发限定迁移仅支持 dev/test")
	}
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return errors.New("业务分发限定迁移需要 PostgreSQL")
	}
	run, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return database.WithDatabaseMigrationLock(run, db, 30*time.Second, func(locked *gorm.DB) error {
		return migrateBusinessRouting(locked.WithContext(run), o)
	})
}

// 调用方持有项目迁移锁。锁定既有审批表后再次核对备份范围，遇到业务占用立即退出。
// 演练执行同一增量两次，明确确认回滚完成后才报告成功。
func migrateBusinessRouting(db *gorm.DB, o routingMigrationOptions) error {
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	finished := false
	defer func() {
		if !finished {
			tx.Rollback()
		}
	}()
	var actual string
	if err := tx.Raw("SELECT current_database()").Scan(&actual).Error; err != nil {
		return err
	}
	if actual != o.database {
		return errors.New("业务分发迁移目标数据库不匹配")
	}
	for _, setting := range []string{"SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'"} {
		if err := tx.Exec(setting).Error; err != nil {
			return err
		}
	}
	table := (&agentmodel.AgentCapabilityApproval{}).TableName()
	if err := tx.Exec("LOCK TABLE " + tx.Statement.Quote(table) + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
		return err
	}
	checkRows := func() error {
		var n int64
		if err := tx.Unscoped().Model(&agentmodel.AgentCapabilityApproval{}).Count(&n).Error; err != nil {
			return err
		}
		if n != o.approvals {
			return errors.New("审批表行数与已确认的恢复点不符")
		}
		return nil
	}
	if err := checkRows(); err != nil {
		return err
	}
	runs := 1
	if o.rollbackOnly {
		runs++
	}
	for i := 0; i < runs; i++ {
		if err := database.MigrateAgentRoutingTables(tx); err != nil {
			return err
		}
		if err := persistence.MigrateRoutingApprovalFields(tx); err != nil {
			return err
		}
		for _, model := range append(database.AgentRoutingModels(), &agentmodel.AgentCapabilityApproval{}) {
			if err := verifyRoutingModel(tx, model); err != nil {
				return err
			}
		}
		if err := checkRows(); err != nil {
			return err
		}
	}
	finished = true
	if o.rollbackOnly {
		return tx.Rollback().Error
	}
	return tx.Commit().Error
}

// 校验当前 schema 下的真实列和有序索引。不能仅凭对象同名认定已完成迁移。
func verifyRoutingModel(tx *gorm.DB, model any) error {
	stmt := &gorm.Statement{DB: tx}
	if err := stmt.Parse(model); err != nil {
		return err
	}
	table := stmt.Schema.Table
	type column struct {
		Name, Type, DefaultValue string
		NotNull                  bool
	}
	var columns []column
	if err := tx.Raw(`SELECT a.attname AS name, format_type(a.atttypid,a.atttypmod) AS type,
		a.attnotnull AS not_null, coalesce(pg_get_expr(d.adbin,d.adrelid),'') AS default_value
		FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid=a.attrelid
		LEFT JOIN pg_catalog.pg_attrdef d ON (d.adrelid,d.adnum)=(a.attrelid,a.attnum)
		WHERE a.attrelid=to_regclass(?) AND a.attnum>0 AND NOT a.attisdropped
		AND c.relkind='r' AND c.relpersistence='p' AND NOT c.relispartition`, table).Scan(&columns).Error; err != nil {
		return err
	}
	got := make(map[string]column, len(columns))
	for _, col := range columns {
		got[col.Name] = col
	}
	for _, name := range stmt.Schema.DBNames {
		field := stmt.Schema.FieldsByDBName[name]
		expected := strings.Replace(tx.Dialector.DataTypeOf(field), "varchar(", "character varying(", 1)
		switch expected {
		case "bigserial":
			expected = "bigint"
		case "timestamptz":
			expected = "timestamp with time zone"
		}
		col, ok := got[name]
		if !ok || col.Type != expected || col.NotNull != (field.NotNull || field.PrimaryKey) ||
			(field.AutoIncrement && !strings.HasPrefix(col.DefaultValue, "nextval(")) ||
			(name == "task_digest" && col.DefaultValue != "''::character varying") ||
			((name == "expires_at" || name == "consumed_at") && col.DefaultValue != "") {
			return fmt.Errorf("业务分发列不兼容 %s.%s", table, name)
		}
	}

	type index struct {
		Name, Columns string
		IsUnique, PK  bool
	}
	var indexes []index
	if err := tx.Raw(`SELECT i.relname AS name,x.indisunique AS is_unique,x.indisprimary AS pk,
		(SELECT string_agg(a.attname,',' ORDER BY k.pos) FROM unnest(x.indkey) WITH ORDINALITY k(num,pos)
		 JOIN pg_catalog.pg_attribute a ON a.attrelid=x.indrelid AND a.attnum=k.num) AS columns
		FROM pg_catalog.pg_index x JOIN pg_catalog.pg_class i ON i.oid=x.indexrelid
		JOIN pg_catalog.pg_am am ON am.oid=i.relam
		WHERE x.indrelid=to_regclass(?) AND x.indisvalid AND x.indisready AND x.indimmediate
		AND x.indpred IS NULL AND x.indexprs IS NULL AND x.indnkeyatts=x.indnatts AND am.amname='btree'`, table).Scan(&indexes).Error; err != nil {
		return err
	}
	byName := make(map[string]index, len(indexes))
	primary := false
	for _, idx := range indexes {
		byName[idx.Name] = idx
		primary = primary || (idx.PK && idx.Columns == "id")
	}
	if !primary {
		return fmt.Errorf("业务分发表缺少主键 %s", table)
	}
	for _, idx := range stmt.Schema.ParseIndexes() {
		var keys []string
		for _, field := range idx.Fields {
			keys = append(keys, field.DBName)
		}
		actual, ok := byName[idx.Name]
		if !ok || actual.IsUnique != (idx.Class == "UNIQUE") || actual.Columns != strings.Join(keys, ",") {
			return fmt.Errorf("业务分发索引不兼容 %s.%s", table, idx.Name)
		}
	}
	return nil
}
