// Package spustatus contains the Core-reviewed adapter for the
// PowerXECommerce read-only skills. A plugin cannot select a transport or sign a grant.
package spustatus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	model "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/ArtisanCloud/PowerX/pkg/utils"
	"github.com/google/uuid"
)

const (
	Plugin          = "com.powerx.plugins.ecommerce"
	Version         = "0.4.15"
	ContractVersion = "1.0.0"
	AgentKey        = "powerx-ecommerce"
	Skill           = Plugin + ".spu-status-query"
	Prefix          = Plugin + ".product.spu.status."
	Prepare         = Prefix + "prepare"
	Inspect         = Prefix + "inspect"
	Read            = Prefix + "read"
	Route           = Prefix + "lookup"
	Action          = Prefix + "show"
	HTTPBase        = "/api/v1"
	internalBase    = "core://plugin-routing/v1/"
)

var ErrUnavailable = errors.New("routing.spu_status_unavailable")

type Operation struct {
	ID, Role, LocalPermission, Version    string
	DescriptorHash, InputHash, OutputHash string
}

// Independent review pins from 462bd1d. Never take execution coordinates,
// grant codes or a replacement set of digests from a plugin catalog.
func Operations() [3]Operation {
	return [3]Operation{
		{Prepare, "prepare", "commerce.spu_status_preparation:read", Version,
			"7386ead411cf4a0b90c270326a7029141410fca71e48a4409651701e7c1f62b5",
			"ae13e1a2f602846ffd0b82bcc08d0af5ea67f8f9a73bb0f83c89c03769c79a7c",
			"1164f9f89b4f8858000dd27203d5d06f688036371cf83fcb1b0495d524e26da3"},
		{Inspect, "inspect", "commerce.spu_status_inspection:read", Version,
			"2d8b8bf9d3dc0e42bac449e177d66686bcd0acc1ade17d40f27756cb55e30f99",
			"7aafea319071ea1a67d45d6bfe92c5f58bd704a764db9d409e2484910d24fddf",
			"a24952fec17d7e2578a098e00d215c24434220d44fbd1b3951fa13563a66b580"},
		{Read, "target", "commerce.spu_status:read", Version,
			"08bc516d8683a19730f94da5b5538be4687f67738594d71d505e29c97c4630ca",
			"8fa377fab0bcf1e91a3be1891182e33e1adbe0990a30beffbcea12a927e6e6ec",
			"75be04bddbf6870c2e9186109b6cd3f9a9d661ef495683e14e0ff3eadae4856b"},
	}
}

// Lookup identifies reserved IDs and their permissions, independently of
// installation. Dispatch and publication must use LookupAt.
func Lookup(id string) (Operation, bool) {
	if id == ListPrepare || id == ListInspect || id == ListRead {
		return LookupAt(id, ListVersion)
	}
	return LookupAt(id, Version)
}

func (o Operation) Permission() string { return Plugin + "." + o.LocalPermission }

// IAM uses the local permission declared in plugin.d/rbac.yaml. The plugin
// owner is checked independently. Only the agent grant uses the qualified ID.
func (o Operation) IAM() (module, resource, action string) {
	left, action, _ := strings.Cut(o.LocalPermission, ":")
	module, resource, _ = strings.Cut(left, ".")
	return module, resource, action
}

func (o Operation) Path() string {
	if strings.HasPrefix(o.ID, ListPrefix) {
		return "/plugin/commerce/spu-list/" + strings.TrimPrefix(o.ID, ListPrefix)
	}
	return "/plugin/commerce/spu-status/" + strings.TrimPrefix(o.ID, Prefix)
}
func (o Operation) Descriptor() string       { return "contracts/capabilities/" + o.ID + ".yaml" }
func (o Operation) Schema(dir string) string { return "contracts/schema/" + dir + "/" + o.ID + ".json" }
func (o Operation) Protocol() model.ProtocolBinding {
	return model.ProtocolBinding{Channel: "core_internal", Method: "INVOKE", Endpoint: internalBase + o.Role, ActorContext: "service_actor", ResourceScope: "tenant"}
}

func (o Operation) Policy() map[string]any {
	route := map[string]any{
		"version": 1, "role": o.Role, "permission_code": o.Permission(),
		"minimum": map[string]any{"effect": "read", "risk": "low", "confirmation": false, "approval": false},
		"fields":  map[string]any{"spu_code": map[string]any{"type": "string", "required": true}},
	}
	if strings.HasPrefix(o.ID, ListPrefix) {
		route["fields"] = map[string]any{"limit": map[string]any{"type": "number", "required": false}}
		if o.ID == ListRead {
			route["inspect_capability_id"] = ListInspect
			route["public_values"] = map[string]string{"spu_list": "商品列表"}
		}
	}
	if o.ID == Read {
		route["inspect_capability_id"] = Inspect
		route["public_values"] = map[string]string{"draft": "草稿", "reviewing": "审核中", "published": "已发布"}
	}
	return map[string]any{"business_routing": route}
}

func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Assets are read through one confined root. Read bounded files once, and
// decode the very bytes checked here even if a deployment changes on disk.
func VerifyAssets(dir string) (map[string][]byte, error) {
	return VerifyPackage(dir, Version)
}

func VerifyPackage(dir, version string) (map[string][]byte, error) {
	ops := PackageOperations(version)
	if len(ops) == 0 {
		return nil, ErrUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	out := make(map[string][]byte, len(ops))
	for _, op := range ops {
		for path, hash := range map[string]string{op.Descriptor(): op.DescriptorHash, op.Schema("input"): op.InputHash, op.Schema("output"): op.OutputHash} {
			raw, err := readAsset(root, path)
			if err != nil || Digest(raw) != hash {
				return nil, ErrUnavailable
			}
			if path == op.Descriptor() {
				out[op.ID] = raw
			}
		}
	}
	return out, nil
}

func readAsset(root *os.Root, path string) ([]byte, error) {
	const limit = 64 << 10
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrUnavailable
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit+1))
}

// Match compares JSON structurally, including exact member spelling and nulls.
// PostgreSQL jsonb may reorder keys. Duplicate keys cannot enter via HTTP.
func Match(raw []byte, expected any) bool {
	encoded, err := json.Marshal(expected)
	var want, got any
	return err == nil && json.Unmarshal(encoded, &want) == nil && utils.DecodeStrictJSON(raw, &got) == nil && reflect.DeepEqual(want, got)
}

func (o Operation) Matches(record *model.CapabilityRecord) bool {
	if record == nil || record.DeletedAt.Valid || record.UUID == uuid.Nil || record.PluginID != Plugin || record.PluginVersion != o.Version ||
		record.CapabilityID != o.ID || record.Status != "published" || record.CapabilitiesHash == "" || record.ProtocolHash == "" ||
		!Match(record.Protocols, []model.ProtocolBinding{o.Protocol()}) || !Match(record.Policy, o.Policy()) {
		return false
	}
	var meta struct {
		Agent      bool     `json:"agent_usable"`
		Risk       string   `json:"risk_level"`
		Version    string   `json:"version"`
		Codes      []string `json:"permission_codes"`
		Descriptor string   `json:"descriptor_sha256"`
		Input      string   `json:"input_sha256"`
		Output     string   `json:"output_sha256"`
	}
	return json.Unmarshal(record.Annotations, &meta) == nil && meta.Agent && meta.Risk == "low" && meta.Version == ContractVersion &&
		slices.Equal(meta.Codes, []string{o.Permission()}) && meta.Descriptor == o.DescriptorHash && meta.Input == o.InputHash && meta.Output == o.OutputHash
}

func ValidCode(code string) bool {
	return code != "" && strings.TrimSpace(code) == code && utf8.ValidString(code) && utf8.RuneCountInString(code) <= 120 &&
		!strings.ContainsRune(code, utf8.RuneError) && strings.IndexFunc(code, unicode.IsControl) == -1
}

// Mentioned does an exact, case-sensitive check on the original turn. A
// selector may copy an example or a prefix of a different, authorized SPU.
// Chinese prose can touch an ASCII code without separating whitespace.
func Mentioned(text, code string) bool {
	if !ValidCode(code) {
		return false
	}
	first, _ := utf8.DecodeRuneInString(code)
	last, _ := utf8.DecodeLastRuneInString(code)
	boundary := func(next, edge rune) bool {
		return unicode.IsSpace(next) || strings.ContainsRune("，。！？、；：‘’“”《》【】（）()[]{}\"',;!?:", next) ||
			(unicode.Is(unicode.Han, next) && edge < utf8.RuneSelf)
	}
	for start := 0; start < len(text); {
		at := strings.Index(text[start:], code)
		if at < 0 {
			return false
		}
		at += start
		end := at + len(code)
		before, _ := utf8.DecodeLastRuneInString(text[:at])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (at == 0 || boundary(before, first)) && (end == len(text) || boundary(after, last)) {
			return true
		}
		start = at + 1
	}
	return false
}
