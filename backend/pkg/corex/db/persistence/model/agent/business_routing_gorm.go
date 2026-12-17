package agent

import (
	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/google/uuid"
	"gorm.io/datatypes"
)

// RoutingRevision keeps the original contract and its preflight dependencies.
// The same source revision may be bound to multiple authorized agents.
type RoutingRevision struct {
	coremodel.PowerUUIDModel
	TenantUUID   uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_routing_revision,priority:1"`
	Env          string         `gorm:"size:32;not null;uniqueIndex:uk_routing_revision,priority:2"`
	SourceKind   string         `gorm:"size:16;not null;uniqueIndex:uk_routing_revision,priority:3"`
	SourceUUID   uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_routing_revision,priority:4"`
	Namespace    string         `gorm:"size:256;not null;uniqueIndex:uk_routing_revision,priority:5"`
	Revision     int64          `gorm:"not null;uniqueIndex:uk_routing_revision,priority:6"`
	Digest       string         `gorm:"size:71;not null"`
	PublishedBy  string         `gorm:"size:256;not null"`
	Definition   datatypes.JSON `gorm:"type:jsonb;not null"`
	Dependencies datatypes.JSON `gorm:"type:jsonb;not null"`
}

// RoutingBinding holds one CAS generation for all namespaces, so two sources
// cannot acquire conflicting actions in separate transactions.
type RoutingBinding struct {
	coremodel.PowerUUIDModel
	TenantUUID uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_routing_agent,priority:1"`
	Env        string         `gorm:"size:32;not null;uniqueIndex:uk_routing_agent,priority:2"`
	AgentUUID  uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_routing_agent,priority:3"`
	Generation uint64         `gorm:"not null"`
	Active     datatypes.JSON `gorm:"type:jsonb;not null"`
	ChangedBy  string         `gorm:"size:256;not null"`
}

type RoutingOverride struct {
	coremodel.PowerUUIDModel
	TenantUUID  uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_routing_override,priority:1"`
	Env         string         `gorm:"size:32;not null;uniqueIndex:uk_routing_override,priority:2"`
	Namespace   string         `gorm:"size:256;not null;uniqueIndex:uk_routing_override,priority:3"`
	Generation  uint64         `gorm:"not null"`
	Epoch       uint64         `gorm:"not null"`
	Constraints datatypes.JSON `gorm:"type:jsonb;not null"`
	ChangedBy   string         `gorm:"size:256;not null"`
}

func (*RoutingRevision) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_revisions"
}

func (*RoutingBinding) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_bindings"
}

func (*RoutingOverride) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_overrides"
}
