package spustatus

import (
	"encoding/json"
	"unicode/utf8"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

func (req Request) listBody() ([]byte, error) {
	if req.Code != "" || req.Limit < 1 || req.Limit > spu.ListMax {
		return nil, spu.ErrUnavailable
	}
	input := map[string]int{"limit": req.Limit}
	body := map[string]any{"contract_version": 1, "operation_uuid": req.Operation, "resource_version": req.Version, "inputs": input}
	if req.ID == spu.ListRead {
		if req.Object == uuid.Nil || !digestPattern.MatchString(req.ObjectVersion) {
			return nil, spu.ErrUnavailable
		}
		body["scope_uuid"], body["scope_version"] = req.Object, req.ObjectVersion
	} else if req.Object != uuid.Nil || req.ObjectVersion != "" {
		return nil, spu.ErrUnavailable
	}
	if req.ID == spu.ListPrepare {
		return json.Marshal(input)
	}
	return json.Marshal(body)
}

// Normalize only after checking the complete, typed plugin response against
// the signed intersection. The generic routing port uses object for scope.
func (req Request) listResult(raw []byte, grant delegation) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, spu.ErrUnavailable
	}
	switch req.ID {
	case spu.ListPrepare:
		if !spu.Match(raw, map[string]any{"ready_to_execute": true, "capability_request": map[string]any{
			"capability_id": spu.ListRead, "payload": map[string]int{"limit": req.Limit},
		}}) {
			return nil, spu.ErrUnavailable
		}
		return map[string]any{"ready_to_execute": true}, nil
	case spu.ListInspect:
		minimum := map[string]any{"effect": "read", "risk": "low", "approval": false, "confirmation": false}
		if !spu.Match(raw, map[string]any{"allowed": true, "tenant_uuid": req.Tenant, "scope_uuid": grant.Reference,
			"scope_version": grant.Version, "minimum": minimum}) {
			return nil, spu.ErrUnavailable
		}
		return map[string]any{"allowed": true, "tenant_uuid": req.Tenant, "object_uuid": grant.Reference,
			"object_version": grant.Version, "minimum": minimum}, nil
	case spu.ListRead:
		var receipt struct {
			Status    string      `json:"status"`
			Tenant    uuid.UUID   `json:"tenant_uuid"`
			Scope     uuid.UUID   `json:"scope_uuid"`
			Version   string      `json:"scope_version"`
			Operation uuid.UUID   `json:"operation_uuid"`
			Receipt   uuid.UUID   `json:"receipt_uuid"`
			Total     *int64      `json:"total"`
			Items     []r.Product `json:"items"`
		}
		if utils.DecodeStrictJSON(raw, &receipt) != nil || !spu.Match(raw, receipt) || receipt.Status != "completed" ||
			receipt.Tenant != req.Tenant || receipt.Operation != req.Operation || receipt.Receipt == uuid.Nil ||
			receipt.Scope != req.Object || receipt.Version != req.ObjectVersion || receipt.Scope != grant.Reference ||
			receipt.Version != grant.Version || receipt.Total == nil || grant.Kind == "explicit" && *receipt.Total > int64(len(grant.IDs)) ||
			int64(len(receipt.Items)) != min(*receipt.Total, int64(req.Limit)) {
			return nil, spu.ErrUnavailable
		}
		page := r.Products{Total: *receipt.Total, Items: receipt.Items}
		if !page.Valid() {
			return nil, spu.ErrUnavailable
		}
		if grant.preset {
			for _, item := range page.Items {
				if !grant.codes[item.Code] {
					return nil, spu.ErrUnavailable
				}
			}
		}
		return map[string]any{"status": "completed", "tenant_uuid": req.Tenant, "operation_uuid": req.Operation,
			"object_uuid": req.Object, "receipt_uuid": receipt.Receipt, "value": "spu_list", "products": page}, nil
	}
	return nil, spu.ErrUnavailable
}
