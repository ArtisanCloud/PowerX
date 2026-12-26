package spustatus

import (
	"os"
	"strings"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

// PresetSchema is deliberately separate from expiring validation grants.
// Only an operator can provision a preset, for one exact installation.
const PresetSchema = "powerx.ecommerce.spu-defaults/v1"

type Preset struct {
	Principal
	Reference      uuid.UUID         `json:"scope_uuid"`
	RevisionNumber int64             `json:"scope_revision"`
	UserIDs        []uuid.UUID       `json:"user_spu_uuids"`
	Products       []ApprovedProduct `json:"agent_products"`
}

type ApprovedProduct struct {
	ID   uuid.UUID `json:"spu_uuid"`
	Code string    `json:"spu_code"`
}

type presetFile struct {
	Schema   string   `json:"schema"`
	Bindings []Preset `json:"bindings"`
}

// InstallationPresets is read on administrative enable, never synthesized
// from a chat request, a plugin manifest or a role name.
func InstallationPresets(env string, tenant, agent uuid.UUID) ([]Preset, error) {
	if os.Getenv(ScopeFileEnv) == "" {
		return nil, nil
	}
	doc, err := readPolicy()
	if err != nil {
		return nil, err
	}
	var rows []Preset
	for _, p := range doc.presets {
		if p.Env == env && p.Tenant == tenant && p.Agent == agent {
			rows = append(rows, p)
		}
	}
	return rows, nil
}

func parsePresets(raw []byte) (policy, error) {
	var file presetFile
	if utils.DecodeStrictJSON(raw, &file) != nil || !spu.Match(raw, file) || file.Schema != PresetSchema || len(file.Bindings) == 0 {
		return policy{}, spu.ErrUnavailable
	}
	doc := policy{Schema: file.Schema, presets: file.Bindings}
	refs := make(map[uuid.UUID]bool)
	type subjectKey struct {
		env                   string
		tenant, agent, member uuid.UUID
	}
	seen := make(map[subjectKey]bool)
	for _, p := range file.Bindings {
		key := subjectKey{p.Env, p.Tenant, p.Agent, p.Member}
		if !p.valid() || strings.TrimSpace(p.Env) != p.Env || strings.TrimSpace(p.Revision) == "" ||
			p.Implementation != spu.ListImage || p.Reference == uuid.Nil || p.RevisionNumber < 1 || p.RevisionNumber >= 1<<53 ||
			seen[key] || refs[p.Reference] || p.UserIDs == nil || p.Products == nil ||
			len(p.UserIDs) > spu.MaxScopeSize || len(p.Products) > spu.MaxScopeSize {
			return policy{}, spu.ErrUnavailable
		}
		seen[key], refs[p.Reference] = true, true
		list := listApproval{
			Principal: p.Principal, Reference: p.Reference, RevisionNumber: p.RevisionNumber, preset: true,
			UserIDs: p.UserIDs, AgentIDs: make([]uuid.UUID, 0, len(p.Products)), codes: make(map[string]bool),
		}
		user, agent, codes := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}, map[string]bool{}
		for _, id := range p.UserIDs {
			if id == uuid.Nil || user[id] {
				return policy{}, spu.ErrUnavailable
			}
			user[id] = true
		}
		for _, item := range p.Products {
			if item.ID == uuid.Nil || agent[item.ID] || !spu.ValidCode(item.Code) || codes[item.Code] {
				return policy{}, spu.ErrUnavailable
			}
			agent[item.ID], codes[item.Code] = true, true
			list.AgentIDs = append(list.AgentIDs, item.ID)
			if user[item.ID] {
				list.codes[item.Code] = true
				doc.Approvals = append(doc.Approvals, approval{Principal: p.Principal, Reference: p.Reference,
					Code: item.Code, object: item.ID, preset: true})
			}
		}
		doc.Lists = append(doc.Lists, list)
	}
	return doc, nil
}
