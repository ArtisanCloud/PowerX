package agent_routing

import (
	"context"
	"encoding/json"
	"errors"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// SPUPublication is a server-generated plan. The endpoint accepts a review
// digest, never a document or a previous installation chosen by the client.
type SPUPublication struct {
	Activation
	previous Source
	source   Source
	scope    Scope
	document []byte
}

type spuDocument struct {
	API        string            `json:"api_version"`
	Namespace  string            `json:"namespace"`
	Revision   int64             `json:"revision"`
	Categories json.RawMessage   `json:"categories,omitempty"`
	Routes     []json.RawMessage `json:"routes"`
}

// Preserve the current namespace and any independent routes. Reject an
// edited status route or a conflicting list route, including a disabled one.
func mergeSPU(current, status, listing []byte, sameInstallation bool) ([]byte, bool, error) {
	var base, addition spuDocument
	s, _ := spu.ForSkill(spu.Skill, spu.ListVersion)
	l, _ := spu.ForSkill(spu.ListSkill, spu.ListVersion)
	if spu.Digest(status) != s.RoutingSHA256 || spu.Digest(listing) != l.RoutingSHA256 ||
		json.Unmarshal(status, &base) != nil || json.Unmarshal(listing, &addition) != nil || len(base.Routes) != 1 || len(addition.Routes) != 1 {
		return nil, false, ErrDependency
	}
	statusRoute, listRoute := base.Routes[0], addition.Routes[0]
	if len(current) > 0 {
		base = spuDocument{}
		if json.Unmarshal(current, &base) != nil || base.Namespace != spu.Plugin || base.API != addition.API {
			return nil, false, ErrConflict
		}
	}
	hasStatus, hasList := false, false
	for _, raw := range base.Routes {
		var route struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &route) != nil {
			return nil, false, ErrConflict
		}
		switch route.ID {
		case spu.Route:
			if hasStatus || !spu.Match(raw, statusRoute) {
				return nil, false, ErrConflict
			}
			hasStatus = true
		case spu.ListRoute:
			if hasList || !spu.Match(raw, listRoute) {
				return nil, false, ErrConflict
			}
			hasList = true
		}
	}
	if !hasStatus || base.Revision < 1 {
		return nil, false, ErrConflict
	}
	if sameInstallation && hasList {
		return current, true, nil
	}
	if !hasList {
		base.Routes = append(base.Routes, listRoute)
	}
	base.Revision++
	raw, err := json.Marshal(base)
	return raw, false, err
}

func (g *Registry) ReviewSPUPublication(ctx context.Context, scope Scope, src Source, status, listing []byte) (*SPUPublication, error) {
	if _, service := Principal(ctx); g == nil || service || !reqctx.IsRoot(ctx) || src.Kind != "plugin" || src.Namespace != spu.Plugin {
		return nil, ErrDenied
	}
	if _, err := g.authorize(ctx, g.db, scope, src, Publish); err != nil {
		return nil, err
	}
	store := repo.NewRoutingRepository(ctx, g.db, scope.Tenant, scope.Env)
	row, err := store.Binding(scope.Agent, false)
	if err != nil {
		return nil, err
	}
	var active map[string]pointer
	if json.Unmarshal(row.Active, &active) != nil || active == nil {
		return nil, ErrDependency
	}
	prev, bound := active[src.Namespace]
	var current []byte
	if bound {
		if prev.Disabled || prev.Source.Kind != src.Kind || prev.Source.ID == uuid.Nil || prev.Source.Namespace != src.Namespace {
			return nil, ErrConflict
		}
		old, err := store.Revision(prev.Revision)
		if err != nil || old.SourceUUID != prev.Source.ID || old.Namespace != src.Namespace || old.SourceKind != src.Kind {
			return nil, ErrConflict
		}
		if _, err := preflight(old, nil); err != nil {
			return nil, err
		}
		current = old.Definition
	}
	document, unchanged, err := mergeSPU(current, status, listing, prev.Source == src)
	if err != nil {
		return nil, err
	}
	pkg, err := r.DecodePackageJSON(document)
	if err != nil || len(document) > 1<<20 {
		return nil, ErrDependency
	}
	out := &SPUPublication{Activation: Activation{Generation: row.Generation, Digest: pkg.Digest()},
		scope: scope, previous: prev.Source, source: src, document: document}
	next, err := store.FindRevision(src.Kind, src.ID, src.Namespace, pkg.Revision())
	if !unchanged && errors.Is(err, gorm.ErrRecordNotFound) {
		deps, err := g.dependencies(ctx, g.db, scope, src, pkg)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(deps)
		if err != nil {
			return nil, err
		}
		next = &m.RoutingRevision{SourceKind: src.Kind, SourceUUID: src.ID, Namespace: src.Namespace,
			Revision: pkg.Revision(), Digest: pkg.Digest(), Definition: document, Dependencies: encoded}
	} else if err != nil || next.Digest != pkg.Digest() || unchanged && next.UUID != prev.Revision {
		return nil, ErrConflict
	}
	if err := g.validateActivation(ctx, g.db, store, scope, src, next, active); err != nil {
		return nil, err
	}
	if unchanged {
		out.Revision = prev.Revision
	}
	return out, nil
}

// The old pointer can only be disabled and transferred together. A failed
// dependency check, stale generation or failed activation rolls both back.
func (g *Registry) PublishSPU(ctx context.Context, p *SPUPublication) (Activation, error) {
	if p == nil || p.Revision != uuid.Nil || p.source.Namespace != spu.Plugin || !reqctx.IsRoot(ctx) {
		return Activation{}, ErrDenied
	}
	var out Activation
	err := g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		registry := *g
		registry.db = tx
		var err error
		if p.previous.ID != uuid.Nil && p.previous != p.source {
			disabled, e := registry.Disable(ctx, p.scope, p.previous, p.Generation)
			if e != nil {
				return e
			}
			out, err = registry.RebindPluginInstallation(ctx, p.scope, p.previous, p.source, disabled.Generation, p.document)
		} else {
			out, err = registry.Publish(ctx, p.scope, p.source, p.Generation, p.document)
		}
		if err != nil {
			return err
		}
		if out.Disabled || out.Digest != p.Digest || out.Revision == uuid.Nil {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return Activation{}, err
	}
	return out, nil
}
