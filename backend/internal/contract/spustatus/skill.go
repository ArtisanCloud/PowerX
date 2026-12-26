package spustatus

import (
	"encoding/json"
	"os"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
)

const (
	SkillPath        = "skills/spu-status-query/"
	SkillSHA256      = "1939dfe70e443d5bf2b4620af20ab9b0fcdd4cc24632613807787e523b5fb104"
	SkillSyncPath    = SkillPath + "locales/zh-CN/skill-sync.json"
	RoutingPath      = SkillPath + "locales/zh-CN/business-routing.v1.json"
	SkillChecksum    = "sha256:" + SkillSHA256
	RegistryBundle   = "plugin-registry://" + Plugin + "/" + Skill + "/" + Version
	RegistryChecksum = "sha256:d8e37b75a3e48946d043f621c3f1b288310bdf03ee55ef684d3f261b320ef19a"
)

// RegistryManifest matches what the plugin sync endpoint materializes from
// the reviewed SkillSyncPath. JSONB may reorder keys and reformat the bytes.
func RegistryManifest(version, bundle, checksum string, raw []byte) bool {
	p, _ := ForSkill(Skill, Version)
	return p.RegistryManifest(version, bundle, checksum, raw)
}

func (p Profile) RegistryManifest(version, bundle, checksum string, raw []byte) bool {
	if version != p.Version || bundle != "plugin-registry://"+Plugin+"/"+p.Skill+"/"+version || checksum != p.RegistryChecksum {
		return false
	}
	var doc map[string]any
	if utils.DecodeStrictJSON(raw, &doc) != nil {
		return false
	}
	canonical, err := json.Marshal(doc)
	return err == nil && "sha256:"+Digest(canonical) == p.RegistryChecksum
}

// VerifySkill checks the installed skill and its exact references. Binding
// still requires a published tenant revision, registration and running image.
func VerifySkill(dir string) error {
	_, err := ReviewedSkillFiles(dir)
	return err
}

// ReviewedSkillFiles returns the same bounded bytes verified under the
// installed root. Publication cannot reopen a path after checking its hash.
func ReviewedSkillFiles(dir string) (map[string][]byte, error) {
	p, _ := ForSkill(Skill, Version)
	return p.ReviewedSkillFiles(dir)
}

func (p Profile) ReviewedSkillFiles(dir string) (map[string][]byte, error) {
	op, ok := LookupAt(p.Read, p.Version)
	if !ok {
		return nil, ErrUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	files := make(map[string][]byte)
	for path, hash := range map[string]string{
		p.Path + "SKILL.md":           p.SkillSHA256,
		p.Path + "schema.input.json":  p.InputSHA256,
		p.Path + "schema.output.json": op.OutputHash,
		p.SyncPath():                  p.SyncSHA256,
		p.RoutingPath():               p.RoutingSHA256,
	} {
		raw, err := readAsset(root, path)
		if err != nil || Digest(raw) != hash {
			return nil, ErrUnavailable
		}
		files[path] = raw
	}
	if p.Version == ListVersion && p.checkQuery(root, files) != nil {
		return nil, ErrUnavailable
	}
	return files, nil
}

// Tool binds the single executable target. The two auxiliary checks are
// pinned by the router and must be independently authorized.
func Tool(capability, contract, implementation string) evidence.ToolDependency {
	p, _ := ForSkill(Skill, Version)
	return p.Tool(capability, contract, implementation)
}

func (p Profile) Tool(capability, contract, implementation string) evidence.ToolDependency {
	op, _ := LookupAt(p.Read, p.Version)
	return evidence.ToolDependency{
		DependencyKey: p.Dependency, ToolKey: p.Read, Version: op.ToolVersion(),
		InputSchema:  evidence.ToolSchemaRef{ID: "powerx://" + p.Read + "/input/v1", SHA256: "sha256:" + op.InputHash},
		OutputSchema: evidence.ToolSchemaRef{ID: "powerx://" + p.Read + "/output/v1", SHA256: "sha256:" + op.OutputHash},
		Permission:   evidence.ToolPermission{Actor: "service_actor", Code: op.Permission()},
		Binding: evidence.ToolBinding{Kind: "capability", Protocol: "core_internal", CapabilityUUID: capability,
			ContractUUID: contract, ProviderVersion: p.Version, ImplementationSHA256: implementation},
	}
}

// Definition uses V5 tool identity with the business router's receipt.
// It must never enter the free-form manifest or calculation executor.
func Definition(t evidence.ToolDependency) map[string]any {
	p, ok := ForOperation(t.ToolKey, t.Binding.ProviderVersion)
	if !ok || t.ToolKey != p.Read {
		return nil
	}
	return map[string]any{
		"schema": "powerx.skill-definition/v2",
		"executor": map[string]any{
			"type": "capability", "capability_id": p.Read, "route_id": p.Route, "output_mode": "business_routing",
		},
		"tool_dependencies": evidence.ToolRequirements{Schema: evidence.ToolRequirementsSchema, Tools: []evidence.ToolDependency{t}},
	}
}

// ParseDefinition only accepts the reviewed route and a single fixed V5 dependency.
func ParseDefinition(raw []byte) (evidence.ToolDependency, error) {
	var definition struct {
		Schema       string                    `json:"schema"`
		Executor     json.RawMessage           `json:"executor"`
		Requirements evidence.ToolRequirements `json:"tool_dependencies"`
	}
	if utils.DecodeStrictJSON(raw, &definition) != nil || len(definition.Requirements.Tools) != 1 {
		return evidence.ToolDependency{}, ErrUnavailable
	}
	t := definition.Requirements.Tools[0]
	p, ok := ForOperation(t.ToolKey, t.Binding.ProviderVersion)
	if !ok || t.ToolKey != p.Read || !evidence.ValidToolDependency(t) || t != p.Tool(t.Binding.CapabilityUUID, t.Binding.ContractUUID, t.Binding.ImplementationSHA256) ||
		!Match(raw, Definition(t)) {
		return evidence.ToolDependency{}, ErrUnavailable
	}
	return t, nil
}
