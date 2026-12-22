package spustatus

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

// The Core operator supplies a private, read-only allowlist outside the
// plugin, Skill, prompts and tenant-editable settings. No implicit grants.
// Replace atomically, or unmount/remove to deny all further requests.
const ScopeFileEnv = "POWERX_SPU_STATUS_GRANTS_FILE"

type Principal struct {
	Env            string    `json:"env"`
	Tenant         uuid.UUID `json:"tenant_uuid"`
	User           uuid.UUID `json:"user_uuid"`
	Member         uuid.UUID `json:"member_uuid"`
	Agent          uuid.UUID `json:"agent_uuid"`
	Installation   uuid.UUID `json:"installation_uuid"`
	Revision       string    `json:"installed_revision"`
	Implementation string    `json:"implementation_sha256"`
}

type approval struct {
	Principal
	Reference uuid.UUID `json:"approval_uuid"`
	Code      string    `json:"spu_code"`
	Expires   time.Time `json:"expires_at"`
	// 仅由安装预设解析器写入，旧合同不能指定或省略过期时间。
	preset bool
	object uuid.UUID
}

type policy struct {
	Schema    string         `json:"schema"`
	Approvals []approval     `json:"approvals"`
	Lists     []listApproval `json:"list_approvals,omitempty"`
	presets   []Preset
}

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var imagePattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (p Principal) valid() bool {
	return p.Env != "" && p.Tenant != uuid.Nil && p.User != uuid.Nil && p.Member != uuid.Nil &&
		p.Agent != uuid.Nil && p.Installation != uuid.Nil && p.Revision != "" && imagePattern.MatchString(p.Implementation)
}

func loadPolicy(p Principal) (policy, error) {
	if !p.valid() {
		return policy{}, spu.ErrUnavailable
	}
	return readPolicy()
}

func readPolicy() (policy, error) {
	const max = 1 << 20
	path := os.Getenv(ScopeFileEnv)
	if !filepath.IsAbs(path) {
		return policy{}, spu.ErrUnavailable
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > max {
		return policy{}, spu.ErrUnavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return policy{}, spu.ErrUnavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0022 != 0 {
		return policy{}, spu.ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil || len(raw) > max {
		return policy{}, spu.ErrUnavailable
	}
	var header struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return policy{}, spu.ErrUnavailable
	}
	if header.Schema == PresetSchema {
		if opened.Mode().Perm()&0077 != 0 {
			return policy{}, spu.ErrUnavailable
		}
		return parsePresets(raw)
	}
	var doc policy
	if utils.DecodeStrictJSON(raw, &doc) != nil || !spu.Match(raw, doc) || doc.Approvals == nil ||
		!(doc.Schema == "powerx.ecommerce.spu-status-grants/v1" && doc.Lists == nil ||
			doc.Schema == grantsV2 && len(doc.Lists) > 0) {
		return policy{}, spu.ErrUnavailable
	}
	refs := make(map[uuid.UUID]bool)
	for _, row := range doc.Approvals {
		if !row.valid() || row.Reference == uuid.Nil || refs[row.Reference] || !spu.ValidCode(row.Code) || row.Expires.IsZero() {
			return policy{}, spu.ErrUnavailable
		}
		refs[row.Reference] = true
	}
	for _, row := range doc.Lists {
		if !row.valid() || row.Reference == uuid.Nil || refs[row.Reference] || row.Expires.IsZero() ||
			row.RevisionNumber < 1 || row.RevisionNumber >= 1<<53 {
			return policy{}, spu.ErrUnavailable
		}
		if _, _, err := row.intersection(); err != nil {
			return policy{}, err
		}
		refs[row.Reference] = true
	}
	return doc, nil
}

func lookupApproval(p Principal, code string, now time.Time) (approval, error) {
	doc, err := loadPolicy(p)
	if err != nil || !spu.ValidCode(code) {
		return approval{}, spu.ErrUnavailable
	}
	var grant approval
	for _, row := range doc.Approvals {
		if row.Principal == p && row.Code == code && (row.preset || row.Expires.After(now)) {
			if grant.Reference != uuid.Nil {
				return approval{}, spu.ErrUnavailable
			}
			grant = row
		}
	}
	if grant.Reference == uuid.Nil {
		return approval{}, spu.ErrUnavailable
	}
	return grant, nil
}
