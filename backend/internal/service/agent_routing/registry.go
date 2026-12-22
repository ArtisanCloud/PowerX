// Package agent_routing manages the trusted business-routing control plane.
// The transport supplies no tenant, source, agent grant or executable payload.
package agent_routing

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrDenied     = errors.New("routing.denied")
	ErrDependency = errors.New("routing.dependency_invalid")
	ErrRevision   = errors.New("routing.revision_conflict")
	ErrConflict   = repo.ErrRoutingConflict
	ErrDisabled   = errors.New("routing.disabled")
)

type Scope struct {
	Tenant, Agent uuid.UUID
	Env           string
}

type Source struct {
	Kind, Namespace string
	ID              uuid.UUID
}

type Operation string

const (
	Publish  Operation = "publish"
	Activate Operation = "activate"
	Disable  Operation = "disable"
	Override Operation = "override"
	Use      Operation = "use"
)

// Directory is supplied by the host. No values from an imported document can
// establish namespace ownership, current authority or the effect of a tool.
type Directory interface {
	Authorize(context.Context, *gorm.DB, Scope, Source, Operation) (string, error)
	Resolve(context.Context, *gorm.DB, Scope, Source, r.Target, string) (Resource, error)
}

type Field struct {
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

type ReadBinding struct {
	SkillPin                                   string `json:",omitempty"`
	Installation                               string `json:",omitempty"`
	ID, Version, PermissionCode, BindingDigest string
	UUID                                       uuid.UUID
}

type Resource struct {
	// 安装修订属于发布快照。单次启用身份只进入任务摘要，避免停用后旧任务复活。
	Installation         string `json:",omitempty"`
	Activation           string `json:"-"`
	Target               r.Target
	UUID                 uuid.UUID
	Binding              r.Binding
	PermissionCode       string
	BindingDigest        string
	Fields               map[string]Field
	RequiresObject       bool
	ExclusiveGroup       string
	PublicValues         map[string]string
	Preparer             *ReadBinding `json:",omitempty"`
	SkillPin             string       `json:",omitempty"`
	ImplementationSHA256 string       `json:",omitempty"`
	Inspector            ReadBinding
	EvidenceReader       ReadBinding
	ReceiptReader        ReadBinding
}

type dependencies struct {
	Categories map[string]r.CategoryRule
	Resources  []Resource
}

type Registry struct {
	db         *gorm.DB
	directory  Directory
	categories map[string]r.CategoryRule
}

var neutral = r.Policy{Effect: "none", Risk: "low"}

// NewRegistry accepts additional host-owned categories at composition time.
// A plugin can derive new categories entirely through the v1 document.
func NewRegistry(db *gorm.DB, directory Directory, extra map[string]r.CategoryRule) (*Registry, error) {
	if db == nil || directory == nil {
		return nil, ErrDependency
	}
	roots := map[string]r.CategoryRule{
		"feedback":              {Minimum: neutral, ReadOnly: true},
		"fact_query":            {Minimum: r.Policy{Effect: "read", Risk: "low"}, ReadOnly: true},
		"knowledge_query":       {Minimum: r.Policy{Effect: "read", Risk: "low"}, ReadOnly: true},
		"collaboration_request": {Minimum: neutral},
		"business_action":       {Minimum: neutral},
	}
	for id, rule := range extra {
		if _, exists := roots[id]; exists || id == "" {
			return nil, ErrDependency
		}
		roots[id] = rule
	}
	return &Registry{db: db, directory: directory, categories: roots}, nil
}

func (s Scope) valid(ctx context.Context) bool {
	return s.Tenant != uuid.Nil && s.Agent != uuid.Nil && s.Env != "" && s.Env == strings.TrimSpace(s.Env) &&
		reqctx.GetTenantUUID(ctx) == s.Tenant.String() && reqctx.GetEnv(ctx) == s.Env
}

func (g *Registry) authorize(ctx context.Context, tx *gorm.DB, scope Scope, src Source, op Operation) (string, error) {
	if !scope.valid(ctx) || src.ID == uuid.Nil || src.Namespace == "" || !slices.Contains([]string{"plugin", "platform", "tenant", "agent"}, src.Kind) ||
		(src.Kind == "agent" && scope.Agent != src.ID) || (src.Kind == "tenant" && scope.Tenant != src.ID) {
		return "", ErrDenied
	}
	actor, err := g.directory.Authorize(ctx, tx, scope, src, op)
	if err != nil || strings.TrimSpace(actor) == "" {
		return "", ErrDenied
	}
	return actor, nil
}

type pointer struct {
	Source   Source
	Revision uuid.UUID
	Epoch    uint64
	Disabled bool
}

type Constraints struct {
	Disabled bool
	Minimum  r.Policy
	// A nonempty allowlist is an additional restriction, never a grant.
	AllowedRoutes []string
}

type Activation struct {
	Revision   uuid.UUID
	Generation uint64
	Digest     string
	Disabled   bool
}

type frozen struct {
	revision *m.RoutingRevision
	pkg      *r.Package
	snapshot *r.Snapshot
	deps     dependencies
}

func (g *Registry) dependencies(ctx context.Context, tx *gorm.DB, scope Scope, src Source, pkg *r.Package) (dependencies, error) {
	deps := dependencies{Categories: g.categories}
	for _, target := range pkg.Dependencies() {
		res, err := g.directory.Resolve(ctx, tx, scope, src, target, "")
		if err != nil || res.Target != target || res.UUID == uuid.Nil || res.Binding.Version == "" {
			return dependencies{}, ErrDependency
		}
		if len(res.Fields) > 64 || len(res.PublicValues) > 128 {
			return dependencies{}, ErrDependency
		}
		for code, label := range res.PublicValues {
			if code == "" || len(code) > 64 || !publicLabel(label) || (code == EmptyResult && res.Binding.Policy.Effect != "read") {
				return dependencies{}, ErrDependency
			}
		}
		for name, f := range res.Fields {
			if !validField(name, f) {
				return dependencies{}, ErrDependency
			}
		}
		if res.Binding.CanResolve && (target.Type != "capability" || res.Binding.Policy.Effect != "read" ||
			res.Binding.Policy.Confirmation || res.Binding.Policy.Approval) {
			return dependencies{}, ErrDependency
		}
		deps.Resources = append(deps.Resources, res)
	}
	return deps, nil
}

func publicLabel(label string) bool {
	if strings.TrimSpace(label) != label || label == "" || !utf8.ValidString(label) || utf8.RuneCountInString(label) > 80 ||
		strings.ContainsAny(label, "<>/@\\=:") || strings.Contains(label, "`") {
		return false
	}
	if _, err := uuid.Parse(label); err == nil {
		return false
	}
	for _, c := range label {
		if !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}

func validField(name string, f Field) bool {
	if name == "" || len(name) > 64 || !slices.Contains([]string{"string", "number", "boolean", "uuid"}, f.Type) {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return !slices.Contains([]string{"env", "agent_id", "agent_uuid", "user_uuid", "subject_uuid", "member_id", "tenant_uuid", "is_root", "context", "authorization", "approved", "confirmed", "approval_uuid", "headers", "method", "url", "endpoint", "capability_id", "capability_uuid", "target", "permission_code", "scope", "session_uuid", "run_uuid"}, name)
}

func preflight(row *m.RoutingRevision, actions map[string]string) (*frozen, error) {
	pkg, err := r.DecodePackageJSON(row.Definition)
	if err != nil || pkg.Digest() != row.Digest || pkg.Revision() != row.Revision || pkg.Namespace() != row.Namespace {
		return nil, ErrDependency
	}
	var deps dependencies
	if json.Unmarshal(row.Dependencies, &deps) != nil || len(deps.Resources) != len(pkg.Dependencies()) {
		return nil, ErrDependency
	}
	resources := make(map[r.Target]Resource, len(deps.Resources))
	cat := r.Catalog{Namespace: row.Namespace, Categories: deps.Categories, Actions: actions, Targets: make(map[r.Target]r.Binding)}
	for _, item := range deps.Resources {
		cat.Targets[item.Target] = item.Binding
		resources[item.Target] = item
	}
	// v1 shares one validated input DTO and object scope between a resolver
	// and its alternatives. Never discover incompatible schemas after a read.
	for _, def := range pkg.Definitions() {
		if def.ResolverID == "" {
			continue
		}
		resolver := resources[r.Target{Type: "capability", ID: def.ResolverID}]
		for _, choice := range def.Choices {
			target, ok := resources[choice]
			if !ok || resolver.RequiresObject != target.RequiresObject || !reflect.DeepEqual(resolver.Fields, target.Fields) {
				return nil, ErrDependency
			}
		}
	}
	snap, err := pkg.Preflight(cat)
	if err != nil {
		return nil, err
	}
	return &frozen{revision: row, pkg: pkg, snapshot: snap, deps: deps}, nil
}

func (g *Registry) live(ctx context.Context, tx *gorm.DB, scope Scope, src Source, resource Resource) (string, error) {
	current, err := g.directory.Resolve(ctx, tx, scope, src, resource.Target, resource.Binding.Version)
	activation := current.Activation
	current.Activation, resource.Activation = "", ""
	if err != nil || !reflect.DeepEqual(current, resource) {
		return "", ErrDependency
	}
	return activation, nil
}

func (g *Registry) Publish(ctx context.Context, scope Scope, src Source, expected uint64, document []byte) (Activation, error) {
	return g.publish(ctx, scope, src, expected, document, nil)
}

// RebindPluginInstallation 只允许内部管理员将已停用的绑定移交给同一插件的新安装。
// 新安装重新核验全部依赖，保留租户限制和旧任务的撤销记录。
func (g *Registry) RebindPluginInstallation(ctx context.Context, scope Scope, previous, next Source, expected uint64, document []byte) (Activation, error) {
	if _, service := Principal(ctx); service || !reqctx.IsRoot(ctx) || previous.Kind != "plugin" ||
		next.Kind != "plugin" || previous.ID == uuid.Nil || previous.ID == next.ID || previous.Namespace != next.Namespace {
		return Activation{}, ErrDenied
	}
	return g.publish(ctx, scope, next, expected, document, &previous)
}

func (g *Registry) publish(ctx context.Context, scope Scope, src Source, expected uint64, document []byte, previous *Source) (Activation, error) {
	if len(document) > 1<<20 {
		return Activation{}, ErrDependency
	}
	pkg, err := r.DecodePackageJSON(document)
	if err != nil {
		return Activation{}, err
	}
	if src.Namespace != pkg.Namespace() {
		return Activation{}, ErrDenied
	}
	return g.change(ctx, scope, src, expected, Publish, pkg.Revision(), pkg, document, previous)
}

// Activate is an explicit pointer move, including rollback and re-enabling.
// A delayed Publish of an old revision cannot implicitly undo an upgrade.
func (g *Registry) Activate(ctx context.Context, scope Scope, src Source, expected uint64, revision int64) (Activation, error) {
	return g.change(ctx, scope, src, expected, Activate, revision, nil, nil, nil)
}

func (g *Registry) Disable(ctx context.Context, scope Scope, src Source, expected uint64) (Activation, error) {
	return g.change(ctx, scope, src, expected, Disable, 0, nil, nil, nil)
}

func (g *Registry) change(ctx context.Context, scope Scope, src Source, expected uint64, op Operation, revision int64, pkg *r.Package, document []byte, previous *Source) (Activation, error) {
	var out Activation
	err := g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		actor, err := g.authorize(ctx, tx, scope, src, op)
		if err != nil {
			return err
		}
		store := repo.NewRoutingRepository(ctx, tx, scope.Tenant, scope.Env)
		row, err := store.Binding(scope.Agent, true)
		if err != nil {
			return err
		}
		active := map[string]pointer{}
		if json.Unmarshal(row.Active, &active) != nil || active == nil {
			return ErrDependency
		}
		old, bound := active[src.Namespace]
		if previous != nil {
			if op != Publish || !bound || old.Source != *previous || !old.Disabled {
				return ErrDenied
			}
			if row.Generation != expected {
				return ErrConflict
			}
		} else if (bound && old.Source != src) || (!bound && op == Disable) {
			return ErrDenied
		}
		next := old
		if op == Disable {
			if row.Generation != expected {
				return ErrConflict
			}
			next.Disabled = true
			next.Epoch++
		} else {
			current, err := store.FindRevision(src.Kind, src.ID, src.Namespace, revision)
			if errors.Is(err, gorm.ErrRecordNotFound) && op == Publish {
				deps, depErr := g.dependencies(ctx, tx, scope, src, pkg)
				if depErr != nil {
					return depErr
				}
				encoded, depErr := json.Marshal(deps)
				if depErr != nil {
					return depErr
				}
				current = &m.RoutingRevision{SourceKind: src.Kind, SourceUUID: src.ID, Namespace: src.Namespace,
					Revision: revision, Digest: pkg.Digest(), PublishedBy: actor, Definition: document, Dependencies: encoded}
				if err = store.InsertRevision(current); err != nil {
					return err
				}
				current, err = store.FindRevision(src.Kind, src.ID, src.Namespace, revision)
			}
			if err != nil {
				return err
			}
			if op == Publish && current.Digest != pkg.Digest() {
				return ErrRevision
			}
			out = Activation{Revision: current.UUID, Generation: row.Generation, Digest: current.Digest, Disabled: old.Disabled}
			if old.Revision == current.UUID && (op == Publish || !old.Disabled) {
				return nil
			}
			if row.Generation != expected {
				return ErrConflict
			}
			if op == Publish && bound && previous == nil {
				prior, err := store.Revision(old.Revision)
				if err != nil || prior.Revision >= revision || old.Disabled {
					return ErrConflict
				}
			}
			if err := g.validateActivation(ctx, tx, store, scope, src, current, active); err != nil {
				return err
			}
			next = pointer{Source: src, Revision: current.UUID, Epoch: old.Epoch}
		}
		active[src.Namespace] = next
		encoded, err := json.Marshal(active)
		if err != nil {
			return err
		}
		out.Generation, out.Disabled, out.Revision = row.Generation+1, next.Disabled, next.Revision
		return store.StoreBinding(row, actor, encoded)
	})
	if err != nil {
		return Activation{}, err
	}
	return out, nil
}

func (g *Registry) validateActivation(ctx context.Context, tx *gorm.DB, store *repo.RoutingRepository, scope Scope, src Source, current *m.RoutingRevision, active map[string]pointer) error {
	actions := map[string]string{}
	routes := map[string]bool{}
	for ns, item := range active {
		if ns == src.Namespace || item.Disabled {
			continue
		}
		row, err := store.Revision(item.Revision)
		if err != nil {
			return err
		}
		other, err := preflight(row, nil)
		if err != nil {
			return err
		}
		for _, def := range other.pkg.Definitions() {
			routes[def.ID] = true
			for _, action := range def.Actions {
				actions[action] = def.ID
			}
		}
	}
	f, err := preflight(current, actions)
	if err != nil {
		return err
	}
	for _, def := range f.pkg.Definitions() {
		if routes[def.ID] {
			return ErrConflict
		}
	}
	for _, res := range f.deps.Resources {
		if _, err := g.live(ctx, tx, scope, src, res); err != nil {
			return err
		}
	}
	return nil
}

func (g *Registry) SetOverride(ctx context.Context, scope Scope, src Source, expected uint64, limits Constraints) error {
	if _, err := r.MergePolicies(limits.Minimum); err != nil {
		return err
	}
	for _, id := range limits.AllowedRoutes {
		if !strings.HasPrefix(id, src.Namespace+".") {
			return ErrDenied
		}
	}
	return g.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		actor, err := g.authorize(ctx, tx, scope, src, Override)
		if err != nil {
			return err
		}
		store := repo.NewRoutingRepository(ctx, tx, scope.Tenant, scope.Env)
		row, err := store.Override(src.Namespace, true)
		if err != nil {
			return err
		}
		if row.Generation != expected {
			return ErrConflict
		}
		if limits.Disabled {
			row.Epoch++
		}
		row.ChangedBy = actor
		row.Constraints, err = json.Marshal(limits)
		if err != nil {
			return err
		}
		return store.StoreOverride(row)
	})
}
