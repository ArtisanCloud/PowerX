package agent_routing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Run is reconstructed by Core from an authenticated admission. None of these
// identifiers is read from model output, headers or arbitrary task metadata.
type Run struct {
	Scope
	ID, Revision, Snapshot uuid.UUID
	Session, Message       uuid.UUID
	Subject                string
	Deadline               time.Time
}

type Action struct {
	ID     string         `json:"action"`
	Inputs map[string]any `json:"inputs"`
}

type Request struct {
	Text   string
	Action *Action
}

type Candidate struct {
	ID          string           `json:"id"`
	Description string           `json:"description"`
	Examples    []string         `json:"examples"`
	Fields      map[string]Field `json:"fields"`
}

// Selector receives semantic examples, never the target, executor or grants.
type Selector func(context.Context, string, []Candidate) ([]byte, error)

type Object struct {
	Tenant  uuid.UUID
	ID      uuid.UUID
	Version string
	Minimum r.Policy
}

type Call struct {
	CountOnly bool
	Run       Run
	Goal      string
	Resource  Resource
	Inputs    map[string]any
	Object    Object
	Operation uuid.UUID
}

type Receipt struct {
	Operation, Ref uuid.UUID
	Tenant, Object uuid.UUID
	// Value is a registered public code, never the raw provider response.
	Value     string
	Condition *bool
	Products  *r.Products `json:"products,omitempty"`
}

// EmptyResult is opt-in. A read adapter must declare it in PublicValues and
// attest it with a scoped receipt. A missing object or a denial is not empty.
const EmptyResult = "empty_result"

type Host interface {
	Inspect(context.Context, Run, Resource, map[string]any) (Object, error)
	Invoke(context.Context, Call) (Receipt, error)
	Reconcile(context.Context, Call) (Receipt, error)
}

// Resolver has an independent read-only port and receipt lookup. Read may not
// invoke the planner, a write endpoint, or another resolver.
type Resolver interface {
	Read(context.Context, Call) ([]byte, error)
	Evidence(context.Context, Run, Resource, uuid.UUID) (r.Evidence, error)
}

type Approvals interface {
	Request(context.Context, *gorm.DB, Run, uuid.UUID, string) (uuid.UUID, error)
	Consume(context.Context, *gorm.DB, Run, uuid.UUID, uuid.UUID, string) error
}

type Options struct {
	Usage           UsageLookup
	Coverage        CoverageProvider
	Approvals       Approvals
	Resolver        Resolver
	ResolverTimeout time.Duration
	MaxResolvers    int
	MaxGoals        int
}

type Router struct {
	registry *Registry
	host     Host
	options  Options
}

func NewRouter(registry *Registry, host Host, options Options) (*Router, error) {
	if registry == nil || host == nil || options.MaxGoals < 1 || options.MaxGoals > 32 ||
		options.MaxResolvers < 0 || options.MaxResolvers > options.MaxGoals ||
		(options.MaxResolvers > 0 && (options.ResolverTimeout <= 0 || options.Resolver == nil)) {
		return nil, ErrDependency
	}
	return &Router{registry: registry, host: host, options: options}, nil
}

// Registry exposes only the authenticated, scoped control plane, not a database handle.
func (o *Router) Registry() *Registry { return o.registry }

func digest(value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func DecodeAction(raw []byte) (*Action, error) {
	var a Action
	var doc map[string]json.RawMessage
	if len(raw) > 16<<10 || utils.DecodeStrictJSON(raw, &a) != nil || json.Unmarshal(raw, &doc) != nil ||
		len(doc) != 2 || doc["action"] == nil || doc["inputs"] == nil || a.Inputs == nil || a.ID == "" || len(a.ID) > 160 {
		return nil, ErrDenied
	}
	return &a, nil
}

type proposal struct {
	Routes    []string       `json:"routes"`
	Inputs    map[string]any `json:"inputs"`
	DependsOn []int          `json:"depends_on,omitempty"`
	When      string         `json:"when,omitempty"`
}

type proposedPlan struct {
	Goals []proposal `json:"goals"`
}

type option struct {
	Candidate
	binding    *boundPackage
	def        r.DefinitionView
	group      string
	activation string
}

type goal struct {
	QueryPin        string        `json:",omitempty"`
	QueryComparison string        `json:",omitempty"`
	Intake          *intakeRecord `json:",omitempty"`
	IntakeHash      string        `json:",omitempty"`
	CountOnly       bool          `json:",omitempty"`
	ResumeRoute     string        `json:",omitempty"`
	SkillPin        string        `json:",omitempty"`
	Activation      string        `json:",omitempty"`
	ID              string
	Decision        r.Decision
	Action          string
	Pin             pin
	Object          Object
	Inputs          map[string]any
	Evidence        *r.Evidence
	DependsOn       []int
	When            string
	Missing         []string
}

func stop(outcome, reason string) r.Decision {
	return r.Decision{ContractVersion: 1, Outcome: outcome, ReasonCode: "routing." + reason}
}

type serviceKey struct{}

type ServicePrincipal struct {
	Plugin, Actor string
}

// WithServicePrincipal is called only after the session loader has rechecked
// the admitted plugin, service actor and current service grants.
func WithServicePrincipal(ctx context.Context, p ServicePrincipal) context.Context {
	return context.WithValue(ctx, serviceKey{}, p)
}

func Principal(ctx context.Context) (ServicePrincipal, bool) {
	p, ok := ctx.Value(serviceKey{}).(ServicePrincipal)
	return p, ok && p.Plugin != "" && p.Actor != ""
}

func Subject(ctx context.Context) string {
	if p, ok := Principal(ctx); ok {
		return p.Plugin + "/" + p.Actor
	}
	return reqctx.GetUserUUID(ctx)
}

func (run Run) valid(ctx context.Context) bool {
	return run.Scope.valid(ctx) && run.ID != uuid.Nil && run.Revision != uuid.Nil && run.Snapshot != uuid.Nil &&
		run.Session != uuid.Nil && run.Message != uuid.Nil && run.Subject != "" && run.Subject == Subject(ctx) && time.Now().Before(run.Deadline)
}

func validateInputs(fields map[string]Field, params map[string]any) ([]string, error) {
	for name, val := range params {
		field, exists := fields[name]
		if !exists || !validField(name, field) {
			return nil, ErrDenied
		}
		text, ok := val.(string)
		switch field.Type {
		case "string":
			if !ok || len(text) > 1024 || strings.TrimSpace(text) == "" {
				return nil, ErrDenied
			}
		case "uuid":
			if id, err := uuid.Parse(text); err != nil || id == uuid.Nil || id.String() != text {
				return nil, ErrDenied
			}
		case "number":
			if n, ok := val.(float64); !ok || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) >= 1<<53 {
				return nil, ErrDenied
			}
		case "boolean":
			if _, ok := val.(bool); !ok {
				return nil, ErrDenied
			}
		}
	}
	var missing []string
	for name, field := range fields {
		if _, ok := params[name]; !ok && field.Required {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing, nil
}

func (route option) target(choice string) (Resource, error) {
	target := route.def.Target
	if route.def.ResolverID != "" {
		var ok bool
		target, ok = route.def.Choices[choice]
		if !ok {
			return Resource{}, ErrDependency
		}
	}
	return route.binding.resource(target)
}

func (o *Router) candidates(ctx context.Context, run Run, packages []boundPackage, action string) ([]option, bool) {
	var available []option
	unavailable := false
	for i := range packages {
		b := &packages[i]
		for _, def := range b.pkg.Definitions() {
			if action != "" && !slices.Contains(def.Actions, action) || action == "" && len(def.Examples) == 0 {
				continue
			}
			if b.actor != run.Subject || !b.contains(def.ID) {
				unavailable = true
				continue
			}
			entry := option{Candidate: Candidate{ID: def.ID, Description: def.Description, Examples: def.Examples}, binding: b, def: def}
			primary, activation, err := o.liveRoute(ctx, o.registry.db, run, b, def)
			if err != nil {
				unavailable = true
				continue
			}
			entry.Fields, entry.group, entry.activation = primary.Fields, primary.ExclusiveGroup, activation
			available = append(available, entry)
		}
	}
	return available, unavailable
}

// liveRoute verifies the complete declared route, including alternatives
// that a resolver did not select. Dispatch uses the task transaction here.
func (o *Router) liveRoute(ctx context.Context, db *gorm.DB, run Run, b *boundPackage, def r.DefinitionView) (Resource, string, error) {
	var primary Resource
	var activations map[string]string
	targets := []r.Target{def.Target}
	if def.ResolverID != "" {
		targets = []r.Target{{Type: "capability", ID: def.ResolverID}}
		for _, t := range def.Choices {
			targets = append(targets, t)
		}
	}
	for index, target := range targets {
		res, err := b.resource(target)
		if err != nil {
			return Resource{}, "", ErrDenied
		}
		activation, err := o.registry.live(ctx, db, run.Scope, b.pin.Source, res)
		if err != nil {
			return Resource{}, "", ErrDenied
		}
		if activation != "" {
			if activations == nil {
				activations = make(map[string]string)
			}
			activations[target.Type+"\x00"+target.ID] = activation
		}
		if index == 0 {
			primary = res
		}
	}
	if len(activations) == 0 {
		return primary, "", nil
	}
	// 判断器分支存于 map，摘要必须与遍历顺序无关。
	fingerprint, err := digest(activations)
	return primary, fingerprint, err
}

// Selection and read-only calls may take time. Recheck the pinned source,
// tenant override and live grants before using the next dependency.
func (o *Router) refresh(ctx context.Context, run Run, opt *option) bool {
	if ctx.Err() != nil || !run.valid(ctx) {
		return false
	}
	entries, _, err := o.registry.open(ctx, o.registry.db, run.Scope, &opt.binding.pin)
	if err != nil || len(entries) != 1 || entries[0].actor != run.Subject || !entries[0].contains(opt.ID) {
		return false
	}
	opt.binding = &entries[0]
	_, activation, err := o.liveRoute(ctx, o.registry.db, run, opt.binding, opt.def)
	return err == nil && activation == opt.activation
}

func (o *Router) proposals(ctx context.Context, req Request, options []option, choose Selector) ([]proposal, error) {
	if req.Action != nil {
		if req.Text != "" || req.Action.ID == "" || len(options) != 1 {
			return nil, ErrDenied
		}
		return []proposal{{Routes: []string{options[0].ID}, Inputs: req.Action.Inputs}}, nil
	}
	if choose == nil || strings.TrimSpace(req.Text) == "" || len(req.Text) > 64<<10 {
		return nil, ErrDenied
	}
	candidates := make([]Candidate, 0, len(options))
	for _, opt := range options {
		candidates = append(candidates, opt.Candidate)
	}
	raw, err := choose(ctx, req.Text, candidates)
	var result proposedPlan
	if err != nil || len(raw) > 32<<10 || utils.DecodeStrictJSON(raw, &result) != nil ||
		result.Goals == nil || len(result.Goals) > o.options.MaxGoals {
		return nil, ErrDenied
	}
	for i, p := range result.Goals {
		if len(p.Routes) == 0 || p.Inputs == nil || len(p.Routes) > len(options) ||
			(p.When != "" && ((p.When != "if_true" && p.When != "if_false") || len(p.DependsOn) != 1)) {
			return nil, ErrDenied
		}
		for j, dep := range p.DependsOn {
			if dep < 0 || dep >= i || slices.Contains(p.DependsOn[:j], dep) {
				return nil, ErrDenied
			}
		}
	}
	return result.Goals, ctx.Err()
}

var errObject = errors.New("routing.object_invalid")

func (o *Router) inspect(ctx context.Context, run Run, res Resource, inputs map[string]any) (Object, error) {
	obj, err := o.host.Inspect(ctx, run, res, inputs)
	if err != nil || obj.Tenant != run.Tenant || (obj.ID == uuid.Nil) != (obj.Version == "") ||
		(obj.ID == uuid.Nil && res.RequiresObject) || strings.TrimSpace(obj.Version) != obj.Version || len(obj.Version) > 256 {
		return Object{}, errObject
	}
	if _, err := r.MergePolicies(obj.Minimum); err != nil {
		return Object{}, errObject
	}
	return obj, nil
}
