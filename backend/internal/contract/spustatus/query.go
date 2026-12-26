package spustatus

import (
	_ "embed"
	"encoding/json"
	"os"
	"slices"

	sc "github.com/ArtisanCloud/PowerX/pkg/corex/agent/requirements/skillcontract"
)

// Keep these reviewed copies for already installed 0.4.16 packages, which
// predate the companions. A present companion must agree byte for byte.
//
//go:embed spu-list.query.json
var listQuery []byte

//go:embed spu-status.query.json
var statusQuery []byte

// Query pins the declaration to the same exact profile as the executable.
// A declaration cannot introduce a new operator, field or output channel.
func (p Profile) Query() (sc.QueryPolicy, string, error) {
	known, ok := ForSkill(p.Skill, ListVersion)
	if !ok || known != p {
		return sc.QueryPolicy{}, "", ErrUnavailable
	}
	raw, pin := statusQuery, "296b93fe603ab44cdce22a84f3d81b6209c5bfae5b4c0f69b31b8a49a65d61ef"
	if p.Read == ListRead {
		raw, pin = listQuery, "e020bb4baa9400e6bf3fa1582189a96898f71f22c2c9b93a5a46d8bd52d267e9"
	}
	policy, err := sc.ParseQuery(raw, pin, p.Skill, p.Version, p.Read)
	if err != nil {
		return sc.QueryPolicy{}, "", ErrUnavailable
	}
	if p.Read == ListRead {
		if policy.Mode != "latest" || policy.Input != "limit" || policy.Maximum != ListMax || policy.Default != ListMax ||
			!slices.Equal(policy.Order, []string{"updated_at:desc", "id:asc"}) || !slices.Equal(policy.Output, []string{"total", "items.spu_code", "items.name", "items.status", "items.updated_at"}) {
			return sc.QueryPolicy{}, "", ErrUnavailable
		}
	} else if policy.Mode != "exact" || policy.Input != "spu_code" || policy.MaximumLength != 120 || !slices.Equal(policy.Output, []string{"value"}) {
		return sc.QueryPolicy{}, "", ErrUnavailable
	}
	return policy, pin, nil
}

func (p Profile) checkQuery(root *os.Root, files map[string][]byte) error {
	policy, pin, err := p.Query()
	if err != nil {
		return err
	}
	var in, out sc.Object
	if json.Unmarshal(files[p.Path+"schema.input.json"], &in) != nil || json.Unmarshal(files[p.Path+"schema.output.json"], &out) != nil || policy.VerifySchemas(in, out) != nil {
		return ErrUnavailable
	}
	path := p.Path + "query-policy.v1.json"
	if _, err := root.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	raw, err := readAsset(root, path)
	if err != nil || Digest(raw) != pin {
		return ErrUnavailable
	}
	return nil
}
