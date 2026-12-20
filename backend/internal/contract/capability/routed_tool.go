package capability

import (
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/google/uuid"
)

// SPUStatusDraft is a typed input to the normal contract service. A
// core_internal profile cannot be opted into by a generic plugin.
func SPUStatusDraft(tenant string) CapabilityContractDraft {
	tool := spu.Tool("", "", "")
	return CapabilityContractDraft{
		TenantUUID: tenant, CapabilityKey: spu.Read, Version: spu.ContractVersion, ProviderID: spu.Plugin,
		DisplayName: "读取获准商品状态", SecurityScope: tool.Permission.Code, ToolGrantRequired: true,
		IOSchemas: []IOSchemaDescriptor{
			{Direction: "input", Format: "json_schema", SchemaURI: tool.InputSchema.ID, SchemaHash: tool.InputSchema.SHA256},
			{Direction: "output", Format: "json_schema", SchemaURI: tool.OutputSchema.ID, SchemaHash: tool.OutputSchema.SHA256},
		},
		TransportPreferences: []TransportPreference{{Transport: "core_internal", Mode: "only"}},
		TransportProfiles:    []TransportProfile{{Transport: "core_internal", Mode: "only", TimeoutMillis: 10000}},
		ErrorTaxonomy: []ErrorTaxonomyEntry{{
			Namespace: spu.Plugin, Category: "routing", Code: "SPU_STATUS_UNAVAILABLE", Severity: "ERROR", Stage: "invoke",
		}},
	}
}

func routedToolContract(d *CapabilityContractDraft) (handled, valid bool) {
	if d.CapabilityKey != spu.Read {
		return false, false
	}
	tid, err := uuid.Parse(d.TenantUUID)
	want := SPUStatusDraft(d.TenantUUID)
	if err != nil || tid == uuid.Nil || tid.String() != d.TenantUUID || d.ProviderID != want.ProviderID ||
		d.Version != want.Version || d.SecurityScope != want.SecurityScope || !d.ToolGrantRequired ||
		len(d.TransportPreferences) != 1 || d.TransportPreferences[0] != want.TransportPreferences[0] ||
		len(d.TransportProfiles) != 1 || len(d.IOSchemas) != 2 {
		return true, false
	}
	p := d.TransportProfiles[0]
	if p.Transport != "core_internal" || p.Mode != "only" || p.TimeoutMillis != want.TransportProfiles[0].TimeoutMillis ||
		p.Streaming || len(p.Retry)+len(p.EndpointSelector)+len(p.QoS) > 0 {
		return true, false
	}
	for _, schema := range want.IOSchemas {
		matched := false
		for _, item := range d.IOSchemas {
			if item.Direction == schema.Direction && item.Format == schema.Format && item.SchemaURI == schema.SchemaURI &&
				item.SchemaHash == schema.SchemaHash && len(item.ValidationRules) == 0 {
				matched = true
			}
		}
		if !matched {
			return true, false
		}
	}
	return true, true
}
