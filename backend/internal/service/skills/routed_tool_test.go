package skills

import (
	"context"
	"strings"
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// An ordinary manifest call has no trusted routing marker. Even a structurally
// valid tool and an exact copy of the public Skill cannot grant one.
func TestSPUStatusRejectsDirectExecutionAndOtherSkills(t *testing.T) {
	tool := spu.Tool(uuid.NewString(), uuid.NewString(), "sha256:"+strings.Repeat("a", 64))
	svc := NewDependencyService(DependencyServiceOptions{Executors: map[string]bool{"capability": true}})
	for _, stage := range []DependencyStage{DependencyPublish, DependencyBind, DependencyExecute} {
		t.Run(string(stage), func(t *testing.T) {
			check := DependencyCheckInput{TenantUUID: uuid.NewString(), Stage: stage, Definition: spu.Definition(tool)}
			assertCode := func(code string) {
				t.Helper()
				var dep *DependencyError
				require.ErrorAs(t, svc.Check(context.Background(), check), &dep)
				require.Equal(t, code, dep.Code)
				require.Equal(t, stage, dep.Stage)
			}
			assertCode("skill.tool_dependency_denied")
			check.skillID, check.checksum = "another.skill", spu.SkillChecksum
			assertCode("skill.tool_dependency_denied")
			check.skillID, check.checksum = spu.Skill, "sha256:"+strings.Repeat("b", 64)
			assertCode("skill.tool_dependency_denied")
			check.checksum = spu.SkillChecksum
			if stage == DependencyExecute {
				assertCode("skill.tool_dependency_denied")
				check.routed = true
			}
			executor := check.Definition["executor"].(map[string]any)
			executor["route_id"] = spu.Route + ".other"
			assertCode("skill.tool_dependency_invalid")
			executor["route_id"] = spu.Route
			executor["url"] = "https://example.invalid"
			assertCode("skill.tool_dependency_invalid")
			delete(executor, "url")
			executor["output_mode"] = "response_envelope"
			assertCode("skill.tool_dependency_invalid")
		})
	}
}
