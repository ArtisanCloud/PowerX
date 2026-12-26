package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements/skillcontract"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
)

var errCoverage = errors.New("skill.coverage_invalid")

// VerifyPluginCoverage checks the original wire shape before any normalization.
func VerifyPluginCoverage(m map[string]any) error {
	ex := nestedManifestMap(m, "executor")
	in := nestedManifestMap(m, "input_schema")
	out := nestedManifestMap(m, "output_schema")
	if err := skillcontract.Verify(ex, in, out); err != nil {
		return fmt.Errorf("%w: %v", errCoverage, err)
	}
	if ex["type"] == skillcontract.Executor {
		if cap, ok := m["capability"]; ok && cap != ex["capability"] {
			return errCoverage
		}
		if actions, ok := m["action_capabilities"]; ok {
			expected, _ := skillcontract.Hash(ex["action_map"])
			actual, err := skillcontract.Hash(actions)
			if err != nil || actual != expected {
				return errCoverage
			}
		}
	}
	return nil
}

// FreezePluginCoverage links a reviewed, immutable artifact to the exact
// registry entry. It creates no executable revision and grants no permission.
func (s *ImportService) FreezePluginCoverage(ctx context.Context, definitions *DefinitionService, skillID, version, expectedPin string, in CreatePackageSourceInput) (*skillmodel.SkillPackageSource, error) {
	record, err := s.registryRepo.GetBySkillVersion(ctx, skillID, version)
	if err != nil {
		return nil, err
	}
	if record.Source != skillmodel.SkillSourcePlugin || record.Status != skillmodel.SkillStatusPublished || record.Checksum != in.Checksum || expectedPin == "" {
		return nil, errCoverage
	}
	m, err := NormalizeManifestJSON(record.ManifestJSON, record.Version)
	if err != nil {
		return nil, err
	}
	if m["skill_id"] != record.SkillID || m["version"] != record.Version || nestedManifestMap(m, "executor")["coverage_sha256"] != expectedPin {
		return nil, errCoverage
	}
	in.StandardManifest = m
	in.SourceKind = skillmodel.SkillPackageSourceExternalImport
	in.SourceRef = record.BundleURI
	return definitions.CreatePackageSource(ctx, in)
}

// AppendReviewedCoverage creates a draft only. Bind the tenant-reviewed V2
// executor to the source selected during import, never to the latest version.
func (s *DefinitionService) AppendReviewedCoverage(ctx context.Context, tenant, draftID, member string, reviewed map[string]any) (*skillmodel.SkillDefinitionDraft, *skillmodel.SkillDefinitionRevision, error) {
	draft, err := s.repo.GetDraft(ctx, tenant, draftID)
	if err != nil {
		return nil, nil, err
	}
	source, err := s.repo.GetPackageSource(ctx, tenant, draft.PackageSourceUUID)
	if err != nil {
		return nil, nil, err
	}
	d, err := attachCoverage(source.StandardManifestJSON, reviewed)
	if err != nil {
		return nil, nil, err
	}
	if nestedManifestMap(d, "coverage_executor")["type"] != skillcontract.Executor {
		return nil, nil, errCoverage
	}
	return s.AppendRevision(ctx, tenant, draftID, member, d, "reviewed plugin coverage", "")
}

// Coverage is carried independently of the reviewed runtime executor. Never
// derive a tenant binding, permission or tool dependency from a plugin.
func attachCoverage(source []byte, definition map[string]any) (map[string]any, error) {
	var m map[string]any
	if err := utils.DecodeStrictJSON(source, &m); err != nil {
		return nil, err
	}
	if err := VerifyPluginCoverage(m); err != nil {
		return nil, err
	}
	ex := nestedManifestMap(m, "executor")
	if ex["type"] != skillcontract.Executor {
		return definition, nil
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		return nil, err
	}
	var d map[string]any
	if err := utils.DecodeStrictJSON(raw, &d); err != nil {
		return nil, err
	}
	if nestedManifestMap(d, "executor")["type"] == "instruction_only" {
		return d, nil
	}
	digest, err := skillcontract.Hash(d["tool_dependencies"])
	if err != nil {
		return nil, err
	}
	for key, value := range map[string]any{"input_schema": m["input_schema"], "output_schema": m["output_schema"], "coverage_executor": ex, "dependency_sha256": digest} {
		if old, present := d[key]; present {
			oldHash, _ := skillcontract.Hash(old)
			expected, _ := skillcontract.Hash(value)
			if oldHash != expected {
				return nil, errCoverage
			}
		}
		d[key] = value
	}
	return d, nil
}

// An immutable package source prevents removing the entire declaration in a
// subsequent edit and publishing it as a legacy revision.
func (s *DefinitionService) checkCoverageSource(ctx context.Context, tenant, draftID string, d map[string]any) error {
	draft, err := s.repo.GetDraft(ctx, tenant, draftID)
	if err != nil {
		return err
	}
	if draft.PackageSourceUUID == "" {
		return nil
	}
	source, err := s.repo.GetPackageSource(ctx, tenant, draft.PackageSourceUUID)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := utils.DecodeStrictJSON(source.StandardManifestJSON, &m); err != nil {
		return err
	}
	ex := nestedManifestMap(m, "executor")
	if ex["type"] == skillcontract.Executor {
		if err := VerifyPluginCoverage(m); err != nil {
			return err
		}
		if nestedManifestMap(d, "coverage_executor")["coverage_sha256"] != ex["coverage_sha256"] {
			return errCoverage
		}
	}
	return nil
}

func checkRevisionCoverage(d map[string]any, runnable bool) error {
	in := nestedManifestMap(d, "input_schema")
	_, declared := in[skillcontract.Key]
	_, marked := d["coverage_executor"]
	_, pinned := d["dependency_sha256"]
	if !declared && !marked && !pinned {
		return nil
	}
	ex := nestedManifestMap(d, "coverage_executor")
	runtime := nestedManifestMap(d, "executor")
	if ex["type"] != skillcontract.Executor || runtime["type"] != "capability" || skillcontract.Verify(ex, in, nestedManifestMap(d, "output_schema")) != nil ||
		runtime["capability_id"] != ex["capability"] {
		return errCoverage
	}
	digest, err := skillcontract.Hash(d["tool_dependencies"])
	if err != nil || d["dependency_sha256"] != digest {
		return errCoverage
	}
	if !runnable {
		return nil
	}
	raw, err := json.Marshal(d["tool_dependencies"])
	var deps ToolRequirementsV2
	if err != nil || utils.DecodeStrictJSON(raw, &deps) != nil || deps.Schema != ToolDependencySchemaV2 || len(deps.Tools) != 1 {
		return errCoverage
	}
	tool := deps.Tools[0]
	terms := nestedManifestMap(in, skillcontract.Key)["terms"].([]any)
	for _, item := range terms {
		term := item.(map[string]any)
		binding := nestedManifestMap(term, "binding")
		if binding["ref"] != tool.ToolKey || binding["version"] != tool.Version || tool.Binding.Kind != "capability" {
			return errCoverage
		}
		// v1 has no resolver for external object, rule or workflow versions.
		if _, conditional := term["when"]; conditional {
			return errors.New("skill.coverage_unresolved_condition")
		}
		if _, pending := term["references"]; pending {
			return errors.New("skill.coverage_unresolved_reference")
		}
	}
	return nil
}
