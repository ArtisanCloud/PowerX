package ai

import (
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"gorm.io/datatypes"
)

const TableModelBindings = "ai_model_bindings"

// ModelBinding 是 AIModelProfile 的连接级扩展。原表仍用于未选择绑定的默认连接。
// Model 保留供应商原始 ID（包括命名空间），不含 PowerX 的连接或 app 前缀。
type ModelBinding struct {
	model.PowerUUIDModel
	TenantUUID     string            `gorm:"type:uuid;not null;uniqueIndex:uk_ai_binding,priority:1"`
	Env            string            `gorm:"size:32;not null;uniqueIndex:uk_ai_binding,priority:2"`
	Provider       string            `gorm:"size:64;not null;uniqueIndex:uk_ai_binding,priority:3"`
	ConnectionUUID string            `gorm:"type:uuid;not null;uniqueIndex:uk_ai_binding,priority:4"`
	App            string            `gorm:"size:64;not null;uniqueIndex:uk_ai_binding,priority:5"`
	Modality       string            `gorm:"size:32;not null;uniqueIndex:uk_ai_binding,priority:6"`
	Model          string            `gorm:"size:256;not null;uniqueIndex:uk_ai_binding,priority:7"`
	Version        int64             `gorm:"not null"`
	Enabled        bool              `gorm:"not null"`
	Policy         datatypes.JSON    `gorm:"type:jsonb;not null"`
	Defaults       datatypes.JSONMap `gorm:"type:jsonb;not null"`
}

func (*ModelBinding) TableName() string { return model.PowerXSchema + "." + TableModelBindings }
func (m *ModelBinding) GetTableName(full bool) string {
	if full {
		return m.TableName()
	}
	return TableModelBindings
}
