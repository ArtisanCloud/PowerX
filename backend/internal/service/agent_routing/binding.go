package agent_routing

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A pin is held only in a server-side run. Changes to the active revision
// do not move it. A disable/re-enable cycle invalidates outstanding grants.
type pin struct {
	Source        Source
	Revision      uuid.UUID
	Digest        string
	Epoch         uint64
	OverrideEpoch uint64
}

type boundPackage struct {
	*frozen
	pin         pin
	constraints Constraints
	actor       string
}

func (b *boundPackage) resource(target r.Target) (Resource, error) {
	for _, res := range b.deps.Resources {
		if res.Target == target {
			return res, nil
		}
	}
	return Resource{}, ErrDependency
}

func (b *boundPackage) contains(routeID string) bool {
	return !b.constraints.Disabled && (len(b.constraints.AllowedRoutes) == 0 || slices.Contains(b.constraints.AllowedRoutes, routeID))
}

func (g *Registry) open(ctx context.Context, tx *gorm.DB, scope Scope, fixed *pin) ([]boundPackage, bool, error) {
	if !scope.valid(ctx) {
		return nil, true, ErrDenied
	}
	store := repo.NewRoutingRepository(ctx, tx, scope.Tenant, scope.Env)
	binding, err := store.Binding(scope.Agent, false)
	if err != nil {
		return nil, true, err
	}
	if binding.ID == 0 && fixed == nil {
		return nil, false, nil
	}
	var active map[string]pointer
	if json.Unmarshal(binding.Active, &active) != nil || len(active) == 0 {
		return nil, true, ErrDependency
	}
	var packages []boundPackage
	for _, ns := range slices.Sorted(maps.Keys(active)) {
		item := active[ns]
		if item.Disabled || (fixed != nil && ns != fixed.Source.Namespace) {
			continue
		}
		if item.Source.Namespace != ns {
			return nil, true, ErrDependency
		}
		actor, err := g.authorize(ctx, tx, scope, item.Source, Use)
		if err != nil {
			continue
		}
		over, err := store.Override(ns, false)
		if err != nil {
			return nil, true, err
		}
		limits := Constraints{Minimum: neutral}
		if over.ID != 0 && json.Unmarshal(over.Constraints, &limits) != nil {
			return nil, true, ErrDependency
		}
		if limits.Disabled {
			continue
		}
		if fixed != nil {
			if item.Source != fixed.Source || item.Epoch != fixed.Epoch || over.Epoch != fixed.OverrideEpoch {
				return nil, true, ErrDisabled
			}
			item.Revision = fixed.Revision
		}
		row, err := store.Revision(item.Revision)
		if err != nil || row.Namespace != ns || row.SourceUUID != item.Source.ID || row.SourceKind != item.Source.Kind ||
			(fixed != nil && row.Digest != fixed.Digest) {
			return nil, true, ErrDependency
		}
		f, err := preflight(row, nil)
		if err != nil {
			return nil, true, ErrDependency
		}
		packages = append(packages, boundPackage{frozen: f, actor: actor, constraints: limits,
			pin: pin{Source: item.Source, Revision: row.UUID, Digest: row.Digest, Epoch: item.Epoch, OverrideEpoch: over.Epoch}})
	}
	if len(packages) == 0 {
		return nil, true, ErrDisabled
	}
	return packages, true, nil
}

func (o *Router) Bound(ctx context.Context, scope Scope) (bool, error) {
	if !scope.valid(ctx) {
		return false, ErrDenied
	}
	row, err := repo.NewRoutingRepository(ctx, o.registry.db, scope.Tenant, scope.Env).Binding(scope.Agent, false)
	if err != nil {
		return false, err
	}
	return row.ID != 0, nil
}
