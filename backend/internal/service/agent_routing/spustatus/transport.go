package spustatus

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Request is constructed only after the catalog, tenant adapter and operation
// binding have been checked. No URL, identity assertion or headers are inputs.
type Request struct {
	ID, Code, ObjectVersion          string
	Tenant, Agent, Operation, Object uuid.UUID
}

type Access struct {
	Principal
	Proof   plugin_mgr.PinnedHTTPIdentity
	Runtime plugin_mgr.PinnedHTTPRuntime
}

type Recheck func(context.Context) (Access, error)

type Forwarder struct {
	issuer string
	key    []byte
}

func NewForwarder(issuer, secret string) *Forwarder {
	return &Forwarder{issuer: strings.TrimSpace(issuer), key: []byte(strings.TrimSpace(secret))}
}

func (r Request) body() ([]byte, error) {
	if r.Operation == uuid.Nil || r.Tenant == uuid.Nil || r.Agent == uuid.Nil || !spu.ValidCode(r.Code) {
		return nil, spu.ErrUnavailable
	}
	input := map[string]string{"spu_code": r.Code}
	if r.ID == spu.Read {
		if r.Object == uuid.Nil || !digestPattern.MatchString(r.ObjectVersion) {
			return nil, spu.ErrUnavailable
		}
	} else if r.Object != uuid.Nil || r.ObjectVersion != "" {
		return nil, spu.ErrUnavailable
	}
	if r.ID == spu.Prepare {
		return json.Marshal(input)
	}
	body := map[string]any{"contract_version": 1, "operation_uuid": r.Operation, "resource_version": spu.Version, "inputs": input}
	if r.ID == spu.Read {
		body["object_uuid"], body["object_version"] = r.Object, r.ObjectVersion
	}
	return json.Marshal(body)
}

func (r Request) authorize(ctx context.Context, recheck Recheck) (Access, approval, error) {
	live, err := recheck(ctx)
	if err != nil || live.Runtime == nil || live.Tenant != r.Tenant || live.Agent != r.Agent ||
		live.Proof.PluginID != spu.Plugin || live.Proof.Version != spu.Version || live.Proof.Generation == "" ||
		live.Proof.ImplementationSHA256 != live.Implementation {
		return Access{}, approval{}, spu.ErrUnavailable
	}
	grant, err := lookupApproval(live.Principal, r.Code, time.Now())
	return live, grant, err
}

// CheckDisclosure performs no plugin call. Use it before replaying a stored
// projection so a former grant cannot be reused to retrieve its value.
func (r Request) CheckDisclosure(ctx context.Context, recheck Recheck) error {
	if recheck == nil || ctx.Err() != nil || r.ID != spu.Read {
		return spu.ErrUnavailable
	}
	_, _, err := r.authorize(ctx, recheck)
	return err
}

// Invoke keeps the service JWT entirely inside the pinned transport. The
// authorization decision is short-lived and checked again before disclosure.
func (f *Forwarder) Invoke(ctx context.Context, r Request, recheck Recheck) (map[string]any, error) {
	op, ok := spu.Lookup(r.ID)
	if !ok || f == nil || f.issuer == "" || len(f.key) == 0 || recheck == nil || ctx.Err() != nil {
		return nil, spu.ErrUnavailable
	}
	body, err := r.body()
	if err != nil || len(body) > 4096 {
		return nil, spu.ErrUnavailable
	}
	live, grant, err := r.authorize(ctx, recheck)
	if err != nil {
		return nil, spu.ErrUnavailable
	}
	now := time.Now()
	expiry := now.Add(10 * time.Second)
	if grant.Expires.Before(expiry) {
		expiry = grant.Expires
	}
	if end, ok := ctx.Deadline(); ok && end.Before(expiry) {
		expiry = end
	}
	expiry = expiry.Truncate(time.Second)
	if !expiry.After(now) {
		return nil, spu.ErrUnavailable
	}
	claims := jwt.MapClaims{
		"iss": f.issuer, "sub": "powerx:business-routing", "aud": []string{"plugin:" + spu.Plugin},
		"tid": grant.Tenant.String(), "plats": []string{"service"}, "iat": now.Unix(), "exp": expiry.Unix(),
		"permission_codes": []string{op.LocalPermission},
	}
	if op.ID != spu.Prepare {
		claims["business_routing"] = map[string]any{
			"agent_key": spu.AgentKey, "agent_uuid": grant.Agent.String(), "user_uuid": grant.User.String(),
			"capability_id": op.ID, "operation_uuid": r.Operation.String(), "body_sha256": spu.Digest(body),
			"granted_spu_code": grant.Code, "user_allowed": true, "agent_allowed": true,
		}
	}
	bearer, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(f.key)
	if err != nil {
		return nil, spu.ErrUnavailable
	}
	send, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	raw, err := live.Runtime.InvokePinnedHTTP(send, live.Proof, plugin_mgr.PinnedHTTPRequest{
		Method: http.MethodPost, Path: spu.HTTPBase + op.Path(), Body: body,
		Headers: map[string]string{"Authorization": "Bearer " + bearer},
	})
	if err != nil || len(raw) > 4096 || send.Err() != nil {
		return nil, spu.ErrUnavailable
	}
	again, latest, err := r.authorize(send, recheck)
	if err != nil || latest != grant || again.Proof != live.Proof || send.Err() != nil || !time.Now().Before(expiry) {
		return nil, spu.ErrUnavailable
	}
	return r.result(raw)
}

func (r Request) result(raw []byte) (map[string]any, error) {
	var result map[string]any
	if utils.DecodeStrictJSON(raw, &result) != nil {
		return nil, spu.ErrUnavailable
	}
	switch r.ID {
	case spu.Prepare:
		expected := map[string]any{"ready_to_execute": true, "capability_request": map[string]any{
			"capability_id": spu.Read, "payload": map[string]string{"spu_code": r.Code},
		}}
		if !spu.Match(raw, expected) {
			return nil, spu.ErrUnavailable
		}
		// The plugin cannot choose the target or rewrite user input.
		return map[string]any{"ready_to_execute": true}, nil
	case spu.Inspect:
		id, _ := result["object_uuid"].(string)
		obj, err := uuid.Parse(id)
		version, _ := result["object_version"].(string)
		if err != nil || obj == uuid.Nil || id != obj.String() || !digestPattern.MatchString(version) ||
			!spu.Match(raw, map[string]any{"allowed": true, "tenant_uuid": r.Tenant, "object_uuid": obj, "object_version": version,
				"minimum": map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}}) {
			return nil, spu.ErrUnavailable
		}
	case spu.Read:
		id, _ := result["receipt_uuid"].(string)
		receipt, err := uuid.Parse(id)
		state, _ := result["value"].(string)
		if err != nil || receipt == uuid.Nil || id != receipt.String() || (state != "draft" && state != "reviewing" && state != "published") ||
			!spu.Match(raw, map[string]any{"status": "completed", "tenant_uuid": r.Tenant, "operation_uuid": r.Operation,
				"object_uuid": r.Object, "receipt_uuid": receipt, "value": state}) {
			return nil, spu.ErrUnavailable
		}
	default:
		return nil, spu.ErrUnavailable
	}
	return result, nil
}
