package agent_routing

import (
	"context"
	"encoding/json"
	"errors"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ReviewInitialPublication 只读预检首次接入。已有不同的包、旧安装或停用记录
// 必须走原有的修订、迁移或重新启用流程。绝不覆盖同一 Agent 的其他路由。
func (g *Registry) ReviewInitialPublication(ctx context.Context, scope Scope, src Source, document []byte) (Activation, error) {
	if g == nil || len(document) > 1<<20 {
		return Activation{}, ErrDependency
	}
	pkg, err := r.DecodePackageJSON(document)
	if err != nil || pkg.Namespace() != src.Namespace || pkg.Revision() != 1 {
		return Activation{}, ErrDependency
	}
	if _, err = g.authorize(ctx, g.db, scope, src, Publish); err != nil {
		return Activation{}, err
	}
	store := repo.NewRoutingRepository(ctx, g.db, scope.Tenant, scope.Env)
	row, err := store.Binding(scope.Agent, false)
	if err != nil {
		return Activation{}, err
	}
	var active map[string]pointer
	if json.Unmarshal(row.Active, &active) != nil || active == nil {
		return Activation{}, ErrDependency
	}
	out := Activation{Generation: row.Generation, Digest: pkg.Digest()}
	current, err := store.FindRevision(src.Kind, src.ID, src.Namespace, pkg.Revision())
	previous, bound := active[src.Namespace]
	if errors.Is(err, gorm.ErrRecordNotFound) && !bound {
		deps, err := g.dependencies(ctx, g.db, scope, src, pkg)
		if err != nil {
			return Activation{}, err
		}
		raw, err := json.Marshal(deps)
		if err != nil {
			return Activation{}, err
		}
		current = &m.RoutingRevision{SourceKind: src.Kind, SourceUUID: src.ID, Namespace: src.Namespace,
			Revision: pkg.Revision(), Digest: pkg.Digest(), Definition: document, Dependencies: raw}
	} else if err != nil || current.Digest != pkg.Digest() {
		return Activation{}, ErrConflict
	}
	if bound {
		if previous.Source != src || previous.Disabled || previous.Revision == uuid.Nil || previous.Revision != current.UUID {
			return Activation{}, ErrConflict
		}
		out.Revision = current.UUID
	}
	if err := g.validateActivation(ctx, g.db, store, scope, src, current, active); err != nil {
		return Activation{}, err
	}
	return out, nil
}
