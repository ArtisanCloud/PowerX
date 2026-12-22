package capability_registry

import (
	"encoding/json"
	"slices"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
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
		if _, duplicate := index[id]; duplicate || manifest == nil || manifest.ID != spu.Plugin || manifest.Version != plugin.Version ||
			plugin.ID != spu.Plugin || entry.Version != spu.ContractVersion ||
			(entry.CapabilityIDAlias != "" && entry.CapabilityIDAlias != id) {
			return spu.ErrUnavailable
		}
		index[id] = i
	}
	if len(index) == 0 {
		return nil
	}
	ops := spu.PackageOperations(plugin.Version)
	if len(index) != len(ops) || (manifest.Endpoints.HTTPBasePath != "" && manifest.Endpoints.HTTPBasePath != spu.HTTPBase) {
		return spu.ErrUnavailable
	}
	assets, err := spu.VerifyPackage(root, plugin.Version)
	if err != nil {
		return err
	}
	for _, op := range ops {
		i, exists := index[op.ID]
		if !exists {
			return spu.ErrUnavailable
		}
		projected, err := routingCatalogEntry(op, entries[i], assets[op.ID])
		if err != nil {
			return err
		}
		entries[i] = projected
	}
	// 电商的源目录用标准 HTTP base 占位符，权限清单用插件内相对路径。
	// 仅在已核验的整组声明中去掉这一固定前缀。所有旧权限仍逐条匹配，
	// 任何一条冲突都要在写入第一条记录前失败。
	const base = "${POWERX_PLUGIN_HTTP_BASE:-/api/v1}"
	for i := range entries {
		entry := &entries[i]
		entry.declaredPermissionsOnly = true
		for j, binding := range entry.Protocols {
			if binding.Channel == "rest" && strings.HasPrefix(binding.Endpoint, base+"/") {
				relative := strings.TrimPrefix(binding.Endpoint, base)
				if strings.ContainsAny(relative, "$?#\\%") || strings.Contains(relative, "//") ||
					strings.Contains("/"+relative+"/", "/../") || strings.Contains("/"+relative+"/", "/./") {
					return spu.ErrUnavailable
				}
				entry.Protocols[j].Endpoint = relative
			}
		}
		if err := validatePluginPermissionDeclarations(plugin.ID, entry.capabilityID(), entry.Protocols, entry.Permissions); err != nil {
			return err
		}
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
	var meta struct {
		Descriptor string `json:"descriptor"`
	}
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
	c.routingContract = op.ToolVersion()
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
