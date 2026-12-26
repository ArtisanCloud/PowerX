package spustatus

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestT009ReviewedQueries(t *testing.T) {
	const fixture = "../../service/agent_routing/spustatus/testdata/0.4.16"
	for _, skill := range []string{Skill, ListSkill} {
		t.Run(skill, func(t *testing.T) {
			p, ok := ForSkill(skill, ListVersion)
			require.True(t, ok)
			policy, pin, err := p.Query()
			require.NoError(t, err)
			require.Equal(t, p.Read, policy.Target)
			original, err := p.ReviewedSkillFiles(fixture)
			require.NoError(t, err)
			root := t.TempDir()
			for name, raw := range original {
				path := filepath.Join(root, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, raw, 0600))
			}
			path := filepath.Join(root, p.Path, "query-policy.v1.json")
			raw := listQuery
			if skill == Skill {
				raw = statusQuery
			}
			require.Equal(t, pin, Digest(raw))
			require.NoError(t, os.WriteFile(path, raw, 0600))
			current, err := p.ReviewedSkillFiles(root)
			require.NoError(t, err)
			require.Equal(t, original, current)
			require.NoError(t, os.WriteFile(path, []byte("{}"), 0600))
			_, err = p.ReviewedSkillFiles(root)
			require.ErrorIs(t, err, ErrUnavailable)
			p.Version = Version
			_, _, err = p.Query()
			require.ErrorIs(t, err, ErrUnavailable)
		})
	}
}
