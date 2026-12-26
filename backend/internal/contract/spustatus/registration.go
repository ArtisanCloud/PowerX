package spustatus

import (
	"encoding/json"
	"time"

	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
)

// Registered requires one active, non-fallback, local adapter for the tenant.
// The router's actual selection is checked separately at dispatch.
func (o Operation) Registered(reg model.CapabilityRegistration, tenant string, now time.Time) bool {
	if reg.ID == 0 || reg.DeletedAt.Valid || reg.TenantUUID != tenant || reg.CapabilityID != o.ID || reg.ContractRef != o.ToolVersion() ||
		reg.Status != "published" || reg.PublishedAt == nil || reg.PublishedAt.IsZero() || reg.PublishedAt.After(now) ||
		reg.FallbackPlanID != nil || len(reg.Adapters) != 1 {
		return false
	}
	a := reg.Adapters[0]
	var labels map[string]string
	return !a.DeletedAt.Valid && a.IsActive && a.RegistrationID == reg.ID && a.TenantUUID == tenant && a.CapabilityID == o.ID &&
		a.TransportType == "core_internal" && a.Endpoint == o.Protocol().Endpoint && a.ServiceRef == "" &&
		a.TimeoutMS > 0 && a.TimeoutMS <= 30000 && json.Unmarshal(a.Labels, &labels) == nil && labels["method"] == "INVOKE"
}
