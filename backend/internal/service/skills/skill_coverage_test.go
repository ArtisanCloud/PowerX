package skills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements/skillcontract"
	skillmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/skills"
	skillrepo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/skills"
	"github.com/stretchr/testify/require"
)

func TestSkillCoverageRegistryToRevision(t *testing.T) {
	f := newDependencyFixture(t)
	require.NoError(t, f.db.AutoMigrate(&skillmodel.SkillRegistryRecord{}))
	registry := skillrepo.NewSkillRegistryRepository(f.db)
	raw, err := os.ReadFile("testdata/skill_coverage_v1.json")
	require.NoError(t, err)
	var discovered PluginSkillManifest
	require.NoError(t, json.Unmarshal(raw, &discovered))
	require.NoError(t, ValidatePluginSkillManifest(discovered))
	imported := NewImportService(registry, nil)
	req := ImportRequest{SkillID: discovered.SkillID, Version: discovered.Version, Source: skillmodel.SkillSourcePlugin,
		BundleURI: "plugin-registry://com.example.inventory/example.inventory/1.0.0", Checksum: "sha256:fixture", Manifest: raw, Operator: "test"}
	_, err = imported.ImportPluginPublished(f.ctx, req, "coverage test")
	require.NoError(t, err)
	_, err = NewInvokeService(registry, nil).Execute(f.ctx, InvokeRequest{TenantUUID: f.tenant, SkillID: req.SkillID}, nil, nil)
	require.ErrorContains(t, err, "skill.tenant_revision_required")
	saved, err := registry.GetLatestPublished(f.ctx, req.SkillID)
	require.NoError(t, err)
	m, err := NormalizeManifestJSON(saved.ManifestJSON, "")
	require.NoError(t, err)
	require.Equal(t, discovered.Executor.CoverageSHA256, nestedManifestMap(m, "executor")["coverage_sha256"])
	repo := skillrepo.NewSkillDefinitionRepository(f.db)
	svc := NewDefinitionService(repo, f.checks)
	artifact := CreatePackageSourceInput{TenantUUID: f.tenant, ArtifactURI: "s3://fixture/skill.tgz", Checksum: req.Checksum, ContentType: "application/gzip", CreatedByMemberUUID: f.member}
	_, err = imported.FreezePluginCoverage(f.ctx, svc, req.SkillID, req.Version, "different", artifact)
	require.ErrorIs(t, err, errCoverage)
	source, err := imported.FreezePluginCoverage(f.ctx, svc, req.SkillID, req.Version, discovered.Executor.CoverageSHA256, artifact)
	require.NoError(t, err)
	draft, _, err := svc.CreateDraft(f.ctx, CreateDefinitionDraftInput{
		TenantUUID: f.tenant, SkillID: req.SkillID, DisplayNameI18n: map[string]string{"zh-CN": "库存"}, DescriptionI18n: map[string]string{"zh-CN": "库存周转"},
		SourceKind: source.SourceKind, PackageSourceUUID: source.UUID.String(), AuthorMemberUUID: f.member,
		InitialDraftStatus: skillmodel.SkillDefinitionDraftStatusInstructionOnly,
		Definition:         map[string]any{"schema": SkillDefinitionSchemaV2, "executor": map[string]any{"type": "instruction_only"}},
	})
	require.NoError(t, err)
	_, rev, err := svc.AppendReviewedCoverage(f.ctx, f.tenant, draft.UUID.String(), f.member, f.definition())
	require.NoError(t, err)
	var def map[string]any
	require.NoError(t, json.Unmarshal(rev.DefinitionJSON, &def))
	require.Equal(t, m["input_schema"], def["input_schema"])
	require.Equal(t, m["output_schema"], def["output_schema"])
	require.Equal(t, m["executor"], def["coverage_executor"])
	digest, err := skillcontract.Hash(f.definition()["tool_dependencies"])
	require.NoError(t, err)
	require.Equal(t, digest, def["dependency_sha256"])
	store := &memorySkillPackageStore{}
	pkg, err := NewPackagePublisher(store).PublishCanonical(f.ctx, CanonicalSkillPackageInput{TenantUUID: f.tenant, SkillID: req.SkillID, RevisionUUID: rev.UUID.String(), DisplayName: "库存", Description: "库存周转", Definition: def})
	require.NoError(t, err)
	gz, err := gzip.NewReader(bytes.NewReader(store.body))
	require.NoError(t, err)
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		h, err := reader.Next()
		require.NoError(t, err)
		if h.Name != "powerx/definition.json" {
			continue
		}
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.JSONEq(t, string(rev.DefinitionJSON), string(data))
		break
	}
	publish := PublishDefinitionInput{TenantUUID: f.tenant, DraftUUID: draft.UUID.String(), ArtifactURI: pkg.ArtifactURI, Checksum: pkg.Checksum, UpdatedByMemberUUID: f.member}
	_, _, err = svc.PublishCurrentRevision(f.ctx, publish)
	require.ErrorContains(t, err, "skill.tool_protocol_unavailable")
	// Model the installed binary only. Catalog, grant, schema and publication checks stay real.
	f.checks.options.PinnedTools = func(_ context.Context, _ DependencyCheckInput, tool ToolDependencyV2, snapshot *skillrepo.ToolCapabilitySnapshot) error {
		require.Equal(t, f.tool.Binding.ImplementationSHA256, tool.Binding.ImplementationSHA256)
		require.Equal(t, uint64(1), snapshot.Registration.Version)
		return nil
	}
	_, _, err = svc.PublishCurrentRevision(f.ctx, publish)
	require.NoError(t, err)
	require.NoError(t, svc.CheckRunnableForAgent(f.ctx, f.tenant, req.SkillID, "dev", f.agent.ID))
	published, err := repo.GetCurrentRevision(f.ctx, f.tenant, draft.UUID.String())
	require.NoError(t, err)
	require.Equal(t, skillmodel.SkillDefinitionRevisionStatusPublished, published.Status)
	require.JSONEq(t, string(rev.DefinitionJSON), string(published.DefinitionJSON))
	for _, stage := range []DependencyStage{DependencyPublish, DependencyBind, DependencyExecute} {
		in := f.input(stage)
		in.Definition = def
		require.NoError(t, f.checks.Check(f.ctx, in))
		for _, key := range []string{"input_schema", "output_schema", "coverage_executor", "tool_dependencies", "dependency_sha256"} {
			old := def[key]
			delete(def, key)
			require.ErrorContains(t, f.checks.Check(f.ctx, in), "skill.coverage_invalid", key)
			def[key] = old
		}
	}
	_, _, err = svc.AppendRevision(f.ctx, f.tenant, draft.UUID.String(), f.member, f.definition(), "lost all markers", "")
	require.NoError(t, err)
	_, _, err = svc.PublishCurrentRevision(f.ctx, publish)
	require.ErrorIs(t, err, errCoverage)
}

func TestSkillCoverageRejectLoss(t *testing.T) {
	raw, err := os.ReadFile("testdata/skill_coverage_v1.json")
	require.NoError(t, err)
	for _, key := range []string{"binding", "source", "required", "output", "evidence", "term", "altered", "cycle", "extra", "version", "missing_pin", "downgrade", "unresolved"} {
		t.Run(key, func(t *testing.T) {
			var m map[string]any
			require.NoError(t, json.Unmarshal(raw, &m))
			input := nestedManifestMap(m, "input_schema")
			term := nestedManifestMap(input, skillcontract.Key)["terms"].([]any)[0].(map[string]any)
			ex := nestedManifestMap(m, "executor")
			switch key {
			case "altered":
				nestedManifestMap(term, "binding")["unit"] = "kg"
			case "cycle":
				term["depends_on"] = []any{"stock"}
			case "extra":
				term["grant"] = true
			case "version":
				nestedManifestMap(input, skillcontract.Key)["schema"] = "v2"
			case "missing_pin":
				delete(ex, "coverage_sha256")
			case "downgrade":
				ex["type"] = "capability"
			case "unresolved":
				term["references"] = []any{map[string]any{"kind": "rule", "ref": "policy", "version": "1.0.0"}}
				ex["coverage_sha256"], err = skillcontract.Digest(ex, input, nestedManifestMap(m, "output_schema"))
				require.NoError(t, err)
				f := newDependencyFixture(t)
				source, err := json.Marshal(m)
				require.NoError(t, err)
				d, err := attachCoverage(source, f.definition())
				require.NoError(t, err)
				require.NoError(t, validateDraftDefinition(d))
				require.ErrorContains(t, checkRevisionCoverage(d, true), "unresolved_reference")
				return
			default:
				delete(term, key)
			}
			data, err := json.Marshal(m)
			require.NoError(t, err)
			_, err = NormalizeManifestJSON(data, "")
			require.ErrorIs(t, err, errCoverage)
		})
	}
}
