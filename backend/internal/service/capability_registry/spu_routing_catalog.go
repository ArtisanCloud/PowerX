package capability_registry

import (
	"encoding/json"
	"slices"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	models "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
)

// prepareRoutingCatalog verifies the entire set before the first catalog
// write. The network snapshot and a local artifact use the same trust root.
// Never publish a fallback exposure when a reviewed descriptor is missing.
func prepareRoutingCatalog(root string, manifest *plugin_mgr.Manifest, plugin pluginMetadata, entries []catalogCapability) error {
	index := map[string]int{}
	for i, entry := range entries {
		id := entry.capabilityID()
		if _, known := spu.Lookup(id); !known {
			continue
		}
		if _, duplicate := index[id]; duplicate || manifest == nil || manifest.ID != spu.Plugin || manifest.Version != spu.Version ||
			plugin.ID != spu.Plugin || plugin.Version != spu.Version || entry.Version != spu.ContractVersion ||
			(entry.CapabilityIDAlias != "" && entry.CapabilityIDAlias != id) {
			return spu.ErrUnavailable
		}
		index[id] = i
	}
	if len(index) == 0 {
		return nil
	}
	if len(index) != len(spu.Operations()) {
		return spu.ErrUnavailable
	}
	assets, err := spu.VerifyAssets(root)
	if err != nil {
		return err
	}
	for _, op := range spu.Operations() {
		i := index[op.ID]
		projected, err := routingCatalogEntry(op, entries[i], assets[op.ID])
		if err != nil {
			return err
		}
		entries[i] = projected
	}
	return nil
}

func routingCatalogEntry(op spu.Operation, incoming catalogCapability, descriptor []byte) (catalogCapability, error) {
	fail := func() (catalogCapability, error) { return catalogCapability{}, spu.ErrUnavailable }
	if spu.Digest(descriptor) != op.DescriptorHash || len(incoming.Protocols) != 1 ||
		(incoming.Status != "active" && incoming.Status != "published") {
		return fail()
	}
	// The catalog SDK may already have removed the default HTTP base.
	path := op.Path()
	http := incoming.Protocols[0]
	if !slices.Contains([]string{path, "${POWERX_PLUGIN_HTTP_BASE:-/api/v1}" + path}, http.Endpoint) ||
		http.Channel != "rest" || http.Method != "POST" || http.ActorContext != "service_actor" || http.ResourceScope != "tenant" ||
		http.AuthType != "bearer" || http.STSDirect || http.RPC != "" || http.ToolRef != "" || (http.SchemaRef != "" && http.SchemaRef != op.Schema("input")) {
		return fail()
	}
	var meta struct { Descriptor string `json:"descriptor"` }
	if json.Unmarshal(incoming.Annotations, &meta) != nil || meta.Descriptor != op.Descriptor() {
		return fail()
	}
	provide := capabilityManifestProvide{ID: op.ID, Version: spu.ContractVersion, Descriptor: op.Descriptor(),
		Schemas: capabilityManifestProvideSchema{Input: op.Schema("input"), Output: op.Schema("output")}}
	c, err := parseDescriptorCapability(descriptor, op.Descriptor(), provide)
	if err != nil || len(c.Protocols) != 1 || len(c.Permissions) != 1 || c.Permissions[0].PermissionCode != op.LocalPermission ||
		c.Permissions[0].APIKey != nil || !strings.HasSuffix(c.Protocols[0].Endpoint, path) {
		return fail()
	}
	c.Protocols[0].Endpoint = path
	if validatePluginPermissionDeclarations(spu.Plugin, op.ID, c.Protocols, c.Permissions) != nil {
		return fail()
	}

	binding := op.Protocol()
	c.routingProtocol = &binding
	c.Policy = mustRawJSON(op.Policy())
	c.Status = "published"
	c.ToolScope = []string{op.Permission()}
	c.Annotations = mustRawJSON(map[string]any{
		"descriptor": op.Descriptor(), "version": spu.ContractVersion, "agent_usable": true, "risk_level": "low",
		"permission_codes": []string{op.Permission()}, "descriptor_sha256": op.DescriptorHash,
		"input_sha256": op.InputHash, "output_sha256": op.OutputHash,
	})
	return c, nil
}
