package spustatus

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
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
	ID, Version, Code, ObjectVersion string
	Limit                            int
	Tenant, Agent, Operation, Object uuid.UUID
}

type Access struct {
	Principal
	Proof   plugin_mgr.PinnedHTTPIdentity
	Runtime plugin_mgr.PinnedHTTPRuntime
	// Presets require an active installation grant and continuing product access.
	PresetReady func(uuid.UUID) bool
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
	profile, ok := spu.ForOperation(r.ID, r.Version)
	if !ok || r.Operation == uuid.Nil || r.Tenant == uuid.Nil || r.Agent == uuid.Nil {
		return nil, spu.ErrUnavailable
	}
	if profile.Read == spu.ListRead {
		return r.listBody()
	}
	if r.Limit != 0 || !spu.ValidCode(r.Code) {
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
	body := map[string]any{"contract_version": 1, "operation_uuid": r.Operation, "resource_version": r.Version, "inputs": input}
	if r.ID == spu.Read {
		body["object_uuid"], body["object_version"] = r.Object, r.ObjectVersion
	}
	return json.Marshal(body)
}

func (r Request) authorize(ctx context.Context, recheck Recheck) (Access, delegation, error) {
	live, err := recheck(ctx)
	if err != nil || live.Runtime == nil || live.Tenant != r.Tenant || live.Agent != r.Agent ||
		live.Proof.PluginID != spu.Plugin || live.Proof.Version != r.Version || live.Proof.Generation == "" ||
		live.Proof.ImplementationSHA256 != live.Implementation {
		return Access{}, delegation{}, spu.ErrUnavailable
	}
	profile, ok := spu.ForOperation(r.ID, r.Version)
	if !ok {
		return Access{}, delegation{}, spu.ErrUnavailable
	}
	var grant delegation
	if profile.Read == spu.ListRead {
		grant, err = lookupList(live.Principal, time.Now())
		if r.ID == spu.ListRead && (grant.Reference != r.Object || grant.Version != r.ObjectVersion) {
			return Access{}, delegation{}, spu.ErrUnavailable
		}
	} else {
		grant.approval, err = lookupApproval(live.Principal, r.Code, time.Now())
	}
	if err != nil || grant.preset && (r.Version != spu.ListVersion ||
		r.ID == spu.Read && grant.object != r.Object || live.PresetReady == nil || !live.PresetReady(grant.Reference)) {
		return Access{}, delegation{}, spu.ErrUnavailable
	}
	return live, grant, nil
}

// CheckDisclosure performs no plugin call. Use it before replaying a stored
// projection so a former grant cannot be reused to retrieve its value.
func (r Request) CheckDisclosure(ctx context.Context, recheck Recheck) error {
	if recheck == nil || ctx.Err() != nil || !spu.IsTarget(r.ID) {
		return spu.ErrUnavailable
	}
	_, _, err := r.authorize(ctx, recheck)
	return err
}

// Invoke keeps the service JWT entirely inside the pinned transport. The
// authorization decision is short-lived and checked again before disclosure.
func (f *Forwarder) Invoke(ctx context.Context, r Request, recheck Recheck) (map[string]any, error) {
	op, ok := spu.LookupAt(r.ID, r.Version)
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
	if !grant.preset && grant.Expires.Before(expiry) {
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
		"iss": f.issuer, "sub": subject, "aud": []string{"plugin:" + spu.Plugin},
		"tid": grant.Tenant.String(), "plats": []string{"service"}, "iat": now.Unix(), "exp": expiry.Unix(),
		"permission_codes": []string{op.LocalPermission},
	}
	if op.Role != "prepare" {
		proof := map[string]any{
			"agent_key": spu.AgentKey, "agent_uuid": grant.Agent.String(), "user_uuid": grant.User.String(),
			"capability_id": op.ID, "operation_uuid": r.Operation.String(), "body_sha256": spu.Digest(body),
			"user_allowed": true, "agent_allowed": true,
		}
		if grant.Kind == "" {
			proof["granted_spu_code"] = grant.Code
		} else {
			proof["tenant_uuid"] = grant.Tenant.String()
			proof["scope_uuid"], proof["scope_revision"] = grant.Reference.String(), grant.RevisionNumber
			proof["scope_kind"], proof["granted_spu_uuids"] = grant.Kind, grant.IDs
			proof["user_all"], proof["agent_all"] = grant.Kind == "tenant", grant.Kind == "tenant"
		}
		claims["business_routing"] = proof
	}
	bearer, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(f.key)
	if err != nil {
		return nil, spu.ErrUnavailable
	}
	send, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	input := plugin_mgr.PinnedHTTPRequest{
		Method: http.MethodPost, Path: spu.HTTPBase + op.Path(), Body: body,
		Headers: map[string]string{"Authorization": "Bearer " + bearer},
	}
	stillAllowed := func() bool {
		again, latest, err := r.authorize(send, recheck)
		return err == nil && reflect.DeepEqual(latest, grant) && again.Proof == live.Proof &&
			send.Err() == nil && time.Now().Before(expiry)
	}
	raw, err := live.Runtime.InvokePinnedHTTP(send, live.Proof, input)
	// Only this pinned, read-only operation guarantees same-operation
	// replay. A truncated/lost response gets one recovery attempt within
	// the original deadline. Do not retry an HTTP rejection or bad receipt.
	var network net.Error
	if r.ID == spu.ListRead && send.Err() == nil &&
		(errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.As(err, &network)) && stillAllowed() {
		raw, err = live.Runtime.InvokePinnedHTTP(send, live.Proof, input)
	}
	maxResult := 4096
	if r.ID == spu.ListRead {
		maxResult = 32 << 10
	}
	if err != nil || len(raw) > maxResult || send.Err() != nil {
		return nil, spu.ErrUnavailable
	}
	if !stillAllowed() {
		return nil, spu.ErrUnavailable
	}
	if grant.Kind != "" {
		return r.listResult(raw, grant)
	}
	result, err := r.result(raw)
	if grant.preset && r.ID == spu.Inspect && result["object_uuid"] != grant.object.String() {
		return nil, spu.ErrUnavailable
	}
	return result, err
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
