package spustatus

import (
	"encoding/json"
	"slices"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/google/uuid"
)

const (
	grantsV2 = "powerx.ecommerce.spu-grants/v2"
	subject  = "powerx:business-routing"
)

// Operator-approved inputs. The model, plugin and caller never supply this
// information. Explicit empty sets and missing sets have different meanings.
type listApproval struct {
	Principal
	Reference      uuid.UUID   `json:"scope_uuid"`
	RevisionNumber int64       `json:"scope_revision"`
	UserAll        bool        `json:"user_all"`
	AgentAll       bool        `json:"agent_all"`
	UserIDs        []uuid.UUID `json:"user_spu_uuids"`
	AgentIDs       []uuid.UUID `json:"agent_spu_uuids"`
	Expires        time.Time   `json:"expires_at"`
	preset         bool
	codes          map[string]bool
}

type delegation struct {
	approval
	IDs            []string
	Kind           string
	RevisionNumber int64
	Version        string
	codes          map[string]bool
}

func (a listApproval) intersection() (string, []string, error) {
	if a.UserIDs == nil || a.AgentIDs == nil || a.UserAll && len(a.UserIDs) > 0 || a.AgentAll && len(a.AgentIDs) > 0 {
		return "", nil, spu.ErrUnavailable
	}
	if a.UserAll && a.AgentAll {
		return "tenant", []string{}, nil
	}
	user := make(map[uuid.UUID]bool)
	for _, id := range a.UserIDs {
		if id == uuid.Nil {
			return "", nil, spu.ErrUnavailable
		}
		user[id] = true
	}
	ids := make([]string, 0)
	if a.AgentAll {
		for id := range user {
			ids = append(ids, id.String())
		}
	} else {
		for _, id := range a.AgentIDs {
			if id == uuid.Nil {
				return "", nil, spu.ErrUnavailable
			}
			if a.UserAll || user[id] {
				ids = append(ids, id.String())
			}
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > spu.MaxScopeSize {
		return "", nil, spu.ErrUnavailable
	}
	return "explicit", ids, nil
}

func lookupList(p Principal, now time.Time) (delegation, error) {
	doc, err := loadPolicy(p)
	if err != nil {
		return delegation{}, err
	}
	var grant delegation
	for _, row := range doc.Lists {
		if row.Principal != p || (!row.preset && !row.Expires.After(now)) {
			continue
		}
		if grant.Reference != uuid.Nil {
			return delegation{}, spu.ErrUnavailable
		}
		kind, ids, err := row.intersection()
		if err != nil {
			return delegation{}, err
		}
		raw, err := json.Marshal([]any{spu.ListVersion, p.Tenant, subject, p.User, p.Agent, row.Reference, row.RevisionNumber, kind, ids})
		if err != nil {
			return delegation{}, spu.ErrUnavailable
		}
		grant = delegation{approval: approval{Principal: p, Reference: row.Reference, Expires: row.Expires, preset: row.preset},
			IDs: ids, Kind: kind, RevisionNumber: row.RevisionNumber, Version: spu.Digest(raw), codes: row.codes}
	}
	if grant.Reference == uuid.Nil {
		return delegation{}, spu.ErrUnavailable
	}
	return grant, nil
}
