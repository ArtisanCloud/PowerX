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
	if version != Version || bundle != RegistryBundle || checksum != RegistryChecksum {
		return false
	}
	var doc map[string]any
	if utils.DecodeStrictJSON(raw, &doc) != nil {
		return false
	}
	canonical, err := json.Marshal(doc)
	return err == nil && "sha256:"+Digest(canonical) == RegistryChecksum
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	files := make(map[string][]byte)
	op, _ := Lookup(Read)
	for path, hash := range map[string]string{
		SkillPath + "SKILL.md":           SkillSHA256,
		SkillPath + "schema.input.json":  "63663fd2705dc2da5613c3db3c0489c1dce618ba143c550a8546cca390547e97",
		SkillPath + "schema.output.json": op.OutputHash,
		SkillSyncPath:                    "fa52b35b95a3b9b6dc04a8ee15b0afecc48174b2f171caf306cc2c0a09ff7efb",
		RoutingPath:                      "d10b8b4f9944b2666fb162b970cde3a495d4352ef81e7269e5e82e2141a307b0",
	} {
		raw, err := readAsset(root, path)
		if err != nil || Digest(raw) != hash {
			return nil, ErrUnavailable
		}
		files[path] = raw
	}
	return files, nil
}

// Tool binds the single executable target. The two auxiliary checks are
// pinned by the router and must be independently authorized.
func Tool(capability, contract, implementation string) evidence.ToolDependency {
	op, _ := Lookup(Read)
	return evidence.ToolDependency{
		DependencyKey: "spu_status", ToolKey: Read, Version: ContractVersion,
		InputSchema:  evidence.ToolSchemaRef{ID: "powerx://" + Read + "/input/v1", SHA256: "sha256:" + op.InputHash},
		OutputSchema: evidence.ToolSchemaRef{ID: "powerx://" + Read + "/output/v1", SHA256: "sha256:" + op.OutputHash},
		Permission:   evidence.ToolPermission{Actor: "service_actor", Code: op.Permission()},
		Binding: evidence.ToolBinding{Kind: "capability", Protocol: "core_internal", CapabilityUUID: capability,
			ContractUUID: contract, ProviderVersion: Version, ImplementationSHA256: implementation},
	}
}

// Definition uses V5 tool identity with the business router's receipt.
// It must never enter the free-form manifest or calculation executor.
func Definition(t evidence.ToolDependency) map[string]any {
	return map[string]any{
		"schema": "powerx.skill-definition/v2",
		"executor": map[string]any{
			"type": "capability", "capability_id": Read, "route_id": Route, "output_mode": "business_routing",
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
	if !evidence.ValidToolDependency(t) || t != Tool(t.Binding.CapabilityUUID, t.Binding.ContractUUID, t.Binding.ImplementationSHA256) ||
		!Match(raw, Definition(t)) {
		return evidence.ToolDependency{}, ErrUnavailable
	}
	return t, nil
}
