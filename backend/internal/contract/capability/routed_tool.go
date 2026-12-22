package capability

import (
	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/google/uuid"
)

// SPUStatusDraft is a typed input to the normal contract service. A
// core_internal profile cannot be opted into by a generic plugin.
func SPUStatusDraft(tenant string) CapabilityContractDraft {
	spec, _ := spu.ForSkill(spu.Skill, spu.Version)
	return SPUDraft(tenant, spec)
}

// SPUDraft pins the immutable V5 schema for the selected installation.
func SPUDraft(tenant string, spec spu.Profile) CapabilityContractDraft {
	title, code := "读取获准商品状态", "SPU_STATUS_UNAVAILABLE"
	if spec.Read == spu.ListRead {
		title, code = "读取获准商品列表", "SPU_LIST_UNAVAILABLE"
	}
	tool := spec.Tool("", "", "")
	return CapabilityContractDraft{
		TenantUUID: tenant, CapabilityKey: spec.Read, Version: tool.Version, ProviderID: spu.Plugin,
		DisplayName: title, SecurityScope: tool.Permission.Code, ToolGrantRequired: true,
		IOSchemas: []IOSchemaDescriptor{
			{Direction: "input", Format: "json_schema", SchemaURI: tool.InputSchema.ID, SchemaHash: tool.InputSchema.SHA256},
			{Direction: "output", Format: "json_schema", SchemaURI: tool.OutputSchema.ID, SchemaHash: tool.OutputSchema.SHA256},
		},
		TransportPreferences: []TransportPreference{{Transport: "core_internal", Mode: "only"}},
		TransportProfiles:    []TransportProfile{{Transport: "core_internal", Mode: "only", TimeoutMillis: 10000}},
		ErrorTaxonomy: []ErrorTaxonomyEntry{{
			Namespace: spu.Plugin, Category: "routing", Code: code, Severity: "ERROR", Stage: "invoke",
		}},
	}
}

func routedToolContract(d *CapabilityContractDraft) (handled, valid bool) {
	if !spu.IsTarget(d.CapabilityKey) {
		return false, false
	}
	tid, err := uuid.Parse(d.TenantUUID)
	version := spu.Version
	if d.CapabilityKey == spu.ListRead || d.Version == spu.StatusToolVersion {
		version = spu.ListVersion
	}
	spec, ok := spu.ForOperation(d.CapabilityKey, version)
	if !ok {
		return true, false
	}
	want := SPUDraft(d.TenantUUID, spec)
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
