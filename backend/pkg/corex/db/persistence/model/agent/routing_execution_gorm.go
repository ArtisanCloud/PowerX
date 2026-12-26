package agent

import (
	"time"

	coremodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/google/uuid"
	"gorm.io/datatypes"
)

// RoutingPlan is claimed before selection. A crash in a resolver leaves a
// non-executable plan, never a reason to repeat a call in the same revision.
type RoutingPlan struct {
	coremodel.PowerUUIDModel
	TenantUUID   uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_route_plan,priority:1"`
	Env          string         `gorm:"size:32;not null;uniqueIndex:uk_route_plan,priority:2"`
	RunUUID      uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_route_plan,priority:3"`
	RevisionUUID uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_route_plan,priority:4"`
	AgentUUID    uuid.UUID      `gorm:"type:uuid;not null"`
	SessionUUID  uuid.UUID      `gorm:"type:uuid;not null"`
	MessageUUID  uuid.UUID      `gorm:"type:uuid;not null"`
	SnapshotUUID uuid.UUID      `gorm:"type:uuid;not null"`
	Subject      string         `gorm:"size:256;not null"`
	Deadline     time.Time      `gorm:"not null"`
	RequestHash  string         `gorm:"size:64;not null"`
	Status       string         `gorm:"size:32;not null"`
	Goals        datatypes.JSON `gorm:"type:jsonb"`
}

type RoutingTask struct {
	coremodel.PowerUUIDModel
	TenantUUID   uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:uk_route_goal,priority:1"`
	Env          string    `gorm:"size:32;not null;uniqueIndex:uk_route_goal,priority:2"`
	PlanUUID     uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:uk_route_goal,priority:3"`
	GoalID       string    `gorm:"size:64;not null;uniqueIndex:uk_route_goal,priority:4"`
	Digest       string    `gorm:"size:64;not null"`
	Status       string    `gorm:"size:32;not null"`
	ReasonCode   string    `gorm:"size:64;not null"`
	Version      uint64    `gorm:"not null"`
	ConfirmedAt  *time.Time
	ConsumedAt   *time.Time
	ExpiresAt    time.Time      `gorm:"not null"`
	ApprovalUUID *uuid.UUID     `gorm:"type:uuid"`
	Operation    *uuid.UUID     `gorm:"type:uuid"`
	Receipt      datatypes.JSON `gorm:"type:jsonb"`
}

// RoutingOperation is separate from a plan revision and the scheduler lease.
type RoutingOperation struct {
	coremodel.PowerUUIDModel
	TenantUUID uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_route_op,priority:1"`
	Env        string         `gorm:"size:32;not null;uniqueIndex:uk_route_op,priority:2"`
	Key        string         `gorm:"size:64;not null;uniqueIndex:uk_route_op,priority:3"`
	TaskUUID   uuid.UUID      `gorm:"type:uuid;not null"`
	Status     string         `gorm:"size:32;not null"`
	Receipt    datatypes.JSON `gorm:"type:jsonb"`
}

// RoutingEvent carries only the safe projection sent to a subscriber.
type RoutingEvent struct {
	coremodel.PowerModel
	TenantUUID uuid.UUID      `gorm:"type:uuid;not null;index:idx_routing_history,priority:1"`
	Env        string         `gorm:"size:32;not null;index:idx_routing_history,priority:2"`
	PlanUUID   uuid.UUID      `gorm:"type:uuid;not null;index:idx_routing_history,priority:3"`
	TaskUUID   uuid.UUID      `gorm:"type:uuid;not null;uniqueIndex:uk_route_event,priority:1"`
	Version    uint64         `gorm:"not null;uniqueIndex:uk_route_event,priority:2"`
	Projection datatypes.JSON `gorm:"type:jsonb;not null"`
}

func (*RoutingPlan) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_plans"
}

func (*RoutingTask) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_tasks"
}

func (*RoutingOperation) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_operations"
}

func (*RoutingEvent) TableName() string {
	return coremodel.PowerXSchema + ".agent_routing_events"
}
