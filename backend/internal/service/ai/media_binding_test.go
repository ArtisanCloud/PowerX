package ai

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	"github.com/ArtisanCloud/PowerX/internal/service/agent"
	hub "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent_model_hub"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

const protocolTestModel = "unlisted/vendor/2026.alpha"

func fixtureConnection(t *testing.T, f *mediaFixture, d agent.ConnectionDraft, modality string) (agent.ConnectionView, agent.BindingInput) {
	t.Helper()
	s := f.s.ai.settings
	v, err := s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	require.NotEmpty(t, v.Version)
	require.Equal(t, d.Primary, v.Primary)
	scope := agent.BindingScope{Provider: d.Provider, ConnectionUUID: v.UUID, Modality: modality}
	workspace, err := s.ConnectionCatalog(f.ctx, mediaTestTenant, "dev", scope, true)
	require.NoError(t, err)
	require.NotEmpty(t, workspace.UpdatedAt)
	require.NotEmpty(t, workspace.Models)
	require.Equal(t, protocolTestModel, workspace.Models[0].ID)
	return v, agent.BindingInput{BindingScope: scope, Model: protocolTestModel, Enabled: true, ConnectionVersion: v.Version}
}
func fixturePolicy(edit string) protocol.Policy {
	return protocol.Policy{Protocol: protocol.Generate, EditProtocol: edit, Limits: protocol.Ceiling(), InputFormats: []string{"png"}, Sizes: []string{"1024x1024"}, Formats: []string{"png"}, Qualities: []string{"high"}, MaxCount: 1}
}
func fixtureImageInputs(f *mediaFixture) []ContentItem {
	return []ContentItem{{Type: "text", Content: "fixture"}, {Type: "image_url", URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(f.png)}}
}
func TestProtocolConnectionIsolationSnapshotAndLimits(t *testing.T) {
	f := newMediaFixture(t)
	s := f.s.ai.settings
	var requests [2]atomic.Int64
	var bindings [2]agent.BindingView
	var drafts [2]agent.ConnectionDraft
	for i := range 2 {
		key := []string{"fixture-first-secret", "fixture-second-secret"}[i]
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.Header.Get("Authorization") == "Bearer powerx-deliberately-invalid-probe-key" {
				w.WriteHeader(401)
				return
			}
			if r.Header.Get("Authorization") != "Bearer "+key {
				t.Error("credential crossed connections")
				w.WriteHeader(401)
				return
			}
			if r.Method == "GET" && r.URL.Path == "/v1/models" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
				return
			}
			requests[i].Add(1)
			if r.URL.Path != "/v1/images/edits" {
				t.Errorf("wrong route %v", r.URL)
				w.WriteHeader(400)
				return
			}
			if i == 0 {
				if r.ParseMultipartForm(1<<20) != nil || r.FormValue("model") != protocolTestModel || len(r.MultipartForm.File["image[]"]) != 1 || r.FormValue("quality") != "high" {
					t.Error("expected multipart edit and original defaults")
					w.WriteHeader(400)
					return
				}
			} else {
				var body struct {
					Model  string
					Images []map[string]string
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != protocolTestModel || len(body.Images) != 1 || body.Images[0]["image_url"] != fixtureImageInputs(f)[1].URL {
					t.Error("expected JSON edit")
					w.WriteHeader(400)
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
		}))
		t.Cleanup(srv.Close)
		d := agent.ConnectionDraft{Provider: "openai", Primary: i == 0, APIKey: key, BaseURL: srv.URL + []string{"/v1", ""}[i], Policy: protocol.DefaultConnection("fixture")}
		d.Policy.MaxImages = i + 1
		_, err := s.ProbeConnectionDraft(f.ctx, mediaTestTenant, "dev", d)
		require.NoError(t, err)
		before, err := s.Connections(f.ctx, mediaTestTenant, "dev", "openai")
		require.NoError(t, err)
		require.Len(t, before, i)
		v, in := fixtureConnection(t, f, d, "image")
		d.UUID = v.UUID
		d.Version = v.Version
		d.APIKey = ""
		drafts[i] = d
		in.Policy = fixturePolicy([]string{protocol.EditMultipart, protocol.EditJSON}[i])
		in.Defaults = map[string]any{"quality": "high", "format": "png"}
		checked, err := s.CheckBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
		require.Equal(t, i+1, checked.Effective.MaxImages)
		b, err := s.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
		require.NotEmpty(t, b.BindingUUID)
		require.EqualValues(t, 1, b.Version)
		_, err = s.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		requireMediaCode(t, err, "AI_BINDING_VERSION_CONFLICT")
		bindings[i] = b
		raw, _ := json.Marshal([]any{v, b})
		require.NotContains(t, string(raw), key)
		_, err = s.ConnectionCatalog(f.ctx, mediaTestTenant, "prod", in.BindingScope, false)
		require.Error(t, err)
		_, err = s.ConnectionCatalog(f.ctx, uuid.NewString(), "dev", in.BindingScope, false)
		require.Error(t, err)
		if i == 0 {
			model, err := f.s.ai.mediaModel(f.ctx, "dev", mediaTestTenant, "openai/"+protocolTestModel, catalog.ImageGeneration)
			require.NoError(t, err)
			require.Equal(t, "openai/"+protocolTestModel, model.ModelKey())
		}
	}
	ctx, _, _ := referenceServiceKey(t, f)
	models, err := f.s.ai.ListMediaModels(ctx, "dev", mediaTestTenant, "openai", "", catalog.ImageGeneration)
	require.NoError(t, err)
	for i, b := range bindings {
		found := false
		for _, item := range models {
			if item.ModelKey != b.ModelKey {
				continue
			}
			found = true
			require.True(t, item.Configured && item.Available && item.Discovered, item.ReasonCode)
			require.Equal(t, i+1, item.Operations[catalog.ImageGeneration].MaxImages)
		}
		require.True(t, found, b.ModelKey)
	}
	input := MediaSubmitInput{Capability: catalog.ImageGeneration, ModelKey: "openai/" + protocolTestModel, Inputs: fixtureImageInputs(f), IdempotencyKey: uuid.NewString()}
	_, err = f.s.Submit(ctx, input)
	requireMediaCode(t, err, "AI_MODEL_CONNECTION_AMBIGUOUS")
	input.ModelKey = bindings[0].ModelKey
	input.Inputs = append(input.Inputs, input.Inputs[1])
	_, err = f.s.Submit(ctx, input)
	requireMediaCode(t, err, "AI_INPUT_LIMIT_EXCEEDED")
	input.Inputs = input.Inputs[:2]
	for i, b := range bindings {
		input.ModelKey = b.ModelKey
		input.IdempotencyKey = uuid.NewString()
		task, err := f.s.Submit(ctx, input)
		require.NoError(t, err)
		var row m.MediaTask
		require.NoError(t, f.db.Where("uuid = ?", task.TaskUUID).First(&row).Error)
		require.Equal(t, b.Policy.EditProtocol, row.ProtocolID)
		for _, v := range []string{"fixture-first-secret", "fixture-second-secret", "127.0.0.1"} {
			require.NotContains(t, string(row.Request), v)
		}
		if i == 0 {
			changed := b.BindingInput
			changed.Policy.EditProtocol = protocol.EditJSON
			changed.Defaults = map[string]any{"format": "png"}
			updated, err := s.SaveBinding(f.ctx, mediaTestTenant, "dev", changed)
			require.NoError(t, err)
			require.NotEqual(t, b.ConfigDigest, updated.ConfigDigest)
		}
		f.consume(t, f.s)
		done, err := f.s.Get(ctx, task.TaskUUID)
		require.NoError(t, err)
		require.Equal(t, "succeeded", done.Status, done.ErrorCode)
		require.Equal(t, b.ModelKey, done.ModelKey)
		require.Len(t, done.Assets, 1)
		again, err := f.s.Submit(ctx, input)
		require.NoError(t, err)
		require.Equal(t, task.TaskUUID, again.TaskUUID)
		require.EqualValues(t, 1, requests[i].Load())
	}
	input.IdempotencyKey = uuid.NewString()
	task, err := f.s.Submit(ctx, input)
	require.NoError(t, err)
	d := drafts[1]
	d.BaseURL = "https://modified.invalid"
	_, err = s.ProbeConnectionDraft(f.ctx, mediaTestTenant, "dev", d)
	requireMediaCode(t, err, "AI_CONNECTION_KEY_REQUIRED")
	d = drafts[1]
	d.Policy.Enabled = false
	_, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	_, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	requireMediaCode(t, err, "AI_CONNECTION_VERSION_CONFLICT")
	models, err = f.s.ai.ListMediaModels(ctx, "dev", mediaTestTenant, "openai", "", catalog.ImageGeneration)
	require.NoError(t, err)
	var inactive *MediaModelItem
	for i := range models {
		if models[i].ModelKey == bindings[1].ModelKey {
			inactive = &models[i]
		}
	}
	require.NotNil(t, inactive)
	require.True(t, inactive.Configured)
	require.False(t, inactive.Available)
	require.Equal(t, "AI_CONNECTION_DISABLED", inactive.ReasonCode)
	input.IdempotencyKey = uuid.NewString()
	_, err = f.s.Submit(ctx, input)
	requireMediaCode(t, err, "AI_CONNECTION_DISABLED")
	f.consume(t, f.s)
	done, err := f.s.Get(ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "failed", done.Status)
	require.Equal(t, "AI_CONNECTION_VERSION_UNAVAILABLE", done.ErrorCode)
	require.EqualValues(t, 1, requests[1].Load())
}
func TestProtocolPaidTrialVerification(t *testing.T) {
	f := newMediaFixture(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		calls.Add(1)
		if r.URL.Path != "/v1/images/generations" {
			t.Errorf("wrong route %v", r.URL)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
	}))
	t.Cleanup(srv.Close)
	_, in := fixtureConnection(t, f, agent.ConnectionDraft{Provider: "openai", APIKey: "fixture", Policy: protocol.DefaultConnection("test"), BaseURL: srv.URL + "/v1"}, "image")
	in.Policy = fixturePolicy(protocol.EditJSON)
	b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
	require.NoError(t, err)
	trial := ImageTrial{Env: "dev", ModelKey: b.ModelKey, Kind: "text_to_image", BindingUUID: b.BindingUUID, ConfigDigest: b.ConfigDigest, Inputs: fixtureImageInputs(f)[:1], IdempotencyKey: uuid.NewString()}
	_, err = f.s.SubmitImageTrial(f.ctx, trial)
	requireMediaCode(t, err, "AI_TRIAL_CONFIRMATION_REQUIRED")
	trial.ConfirmCost = true
	service, _, _ := referenceServiceKey(t, f)
	_, err = f.s.SubmitImageTrial(service, trial)
	require.Error(t, err)
	trial.Kind = "image_edit"
	_, err = f.s.SubmitImageTrial(f.ctx, trial)
	requireMediaCode(t, err, "AI_TRIAL_INVALID")
	trial.Kind = "text_to_image"
	require.Zero(t, calls.Load())
	task, err := f.s.SubmitImageTrial(f.ctx, trial)
	require.NoError(t, err)
	again, err := f.s.SubmitImageTrial(f.ctx, trial)
	require.NoError(t, err)
	require.Equal(t, task.TaskUUID, again.TaskUUID)
	f.consume(t, f.s)
	done, err := f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Status, done.ErrorCode)
	latest := func(b agent.BindingView) Verification {
		v, err := f.s.ai.BindingVerifications(f.ctx, "dev", []agent.BindingView{b})
		require.NoError(t, err)
		require.Len(t, v[b.BindingUUID], 1)
		return v[b.BindingUUID][0]
	}
	v := latest(b)
	require.True(t, v.Verified)
	require.Equal(t, protocol.Generate, v.Protocol)
	require.Equal(t, 200, v.HTTPStatus)
	require.Equal(t, task.TaskUUID, v.TaskUUID)
	items, err := f.s.ai.ListMediaModels(service, "dev", mediaTestTenant, "openai", "", catalog.ImageGeneration)
	require.NoError(t, err)
	var flags map[string]bool
	for _, item := range items {
		if item.ModelKey == b.ModelKey {
			flags = item.Operations[catalog.ImageGeneration].Verified
		}
	}
	require.True(t, flags["text_to_image"])
	require.False(t, flags["image_edit"])
	require.False(t, flags["multi_reference"])
	updated := b.BindingInput
	updated.Policy.MaxImages = 2
	newer, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", updated)
	require.NoError(t, err)
	require.Equal(t, "stale", latest(newer).Status)
	trial.IdempotencyKey = uuid.NewString()
	_, err = f.s.SubmitImageTrial(f.ctx, trial)
	requireMediaCode(t, err, "AI_TRIAL_CONFIGURATION_CHANGED")
	require.EqualValues(t, 1, calls.Load())
}

func TestProtocolQuotaAndKeylessGateway(t *testing.T) {
	f := newMediaFixture(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected bearer header on keyless connection")
		}
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		if r.URL.Path != "/v1/images/generations" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
	}))
	t.Cleanup(srv.Close)
	s := f.s.ai.settings
	target := hub.ProviderProfile{Env: "dev", TenantUUID: mediaTestTenant, Name: "provider-cost-scope", PrimaryEndpoint: srv.URL}
	target.UUID = uuid.New()
	require.NoError(t, f.db.Create(&target).Error)
	d := agent.ConnectionDraft{Provider: "openai_compatible", Policy: protocol.DefaultConnection("test"), BaseURL: srv.URL}
	d.Policy.QuotaProfileID = uuid.NewString()
	_, err := s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	requireMediaCode(t, err, "AI_MODEL_CONFIGURATION_INVALID")
	d.Policy.QuotaProfileID = target.UUID.String()
	_, in := fixtureConnection(t, f, d, "image")
	in.Policy = protocol.Policy{Protocol: protocol.Generate}
	b, err := s.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
	require.NoError(t, err)
	trial := ImageTrial{Env: "dev", ModelKey: b.ModelKey, Kind: "text_to_image", BindingUUID: b.BindingUUID, ConfigDigest: b.ConfigDigest, Inputs: fixtureImageInputs(f)[:1], IdempotencyKey: uuid.NewString(), ConfirmCost: true}
	task, err := f.s.SubmitImageTrial(f.ctx, trial)
	require.NoError(t, err)
	ledger := hub.CostQuotaLedger{TenantUUID: mediaTestTenant, Env: "dev", ProviderProfileID: &target.UUID, BudgetPeriod: "monthly", QuotaLimit: 10, UsageActual: 10}
	ledger.UUID = uuid.New()
	require.NoError(t, f.db.Create(&ledger).Error)
	replay, err := f.s.SubmitImageTrial(f.ctx, trial)
	require.NoError(t, err)
	require.Equal(t, task.TaskUUID, replay.TaskUUID)
	f.consume(t, f.s)
	done, err := f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "AI_QUOTA_EXHAUSTED", done.ErrorCode)
	items, err := f.s.ai.ListMediaModels(f.ctx, "dev", mediaTestTenant, "openai_compatible", "", catalog.ImageGeneration)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.True(t, items[0].Configured)
	require.False(t, items[0].Available)
	require.Equal(t, "AI_QUOTA_EXHAUSTED", items[0].ReasonCode)
	input := MediaSubmitInput{Capability: catalog.ImageGeneration, ModelKey: b.ModelKey, Inputs: trial.Inputs, IdempotencyKey: uuid.NewString()}
	_, err = f.s.Submit(f.ctx, input)
	requireMediaCode(t, err, "AI_QUOTA_EXHAUSTED")
	require.NoError(t, f.db.Model(&ledger).Updates(map[string]any{"usage_actual": 1, "provider_profile_id": nil, "enforcement_state": datatypes.JSONMap{"action": "degrade"}}).Error)
	_, err = f.s.Submit(f.ctx, input)
	requireMediaCode(t, err, "AI_QUOTA_DEGRADATION_REQUIRED")
	require.Zero(t, calls.Load())
	require.NoError(t, f.db.Model(&ledger).Update("enforcement_state", datatypes.JSONMap{}).Error)
	task, err = f.s.Submit(f.ctx, input)
	require.NoError(t, err)
	f.consume(t, f.s)
	done, err = f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Status, done.ErrorCode)
	require.EqualValues(t, 1, calls.Load())
}

func TestLegacyQueuedTaskWithoutSnapshotNeverPosts(t *testing.T) {
	f := newMediaFixture(t)
	task, err := f.s.Submit(f.ctx, videoInput())
	require.NoError(t, err)
	var row m.MediaTask
	require.NoError(t, f.db.Where("uuid=?", task.TaskUUID).First(&row).Error)
	var old map[string]any
	require.NoError(t, json.Unmarshal(row.Request, &old))
	require.NotEmpty(t, old["runtime_digest"])
	delete(old, "runtime_digest")
	raw, err := json.Marshal(old)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&row).Update("request", datatypes.JSON(raw)).Error)
	f.consume(t, f.s)
	result, err := f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "failed", result.Status)
	require.Equal(t, "AI_TASK_CONFIGURATION_UNAVAILABLE", result.ErrorCode)
	require.Zero(t, f.generations.Load())
}

// Explicit "none" must neither reuse nor persist the previous Bearer credential.
// An omitted scheme and an empty password field continue to retain it.
func TestProtocolAuthenticationIsScopedAndExplicit(t *testing.T) {
	f := newMediaFixture(t)
	s := f.s.ai.settings
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("saved key sent after selecting no authentication")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
	}))
	t.Cleanup(srv.Close)
	d := agent.ConnectionDraft{Provider: "openai_compatible", APIKey: "fixture-key", BaseURL: srv.URL, Primary: true, Policy: protocol.DefaultConnection("test")}
	v, err := s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	require.Equal(t, "bearer", v.AuthScheme)
	require.True(t, v.HasKey)
	d.APIKey, d.Version, d.UUID = "", v.Version, v.UUID
	v, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	require.True(t, v.HasKey)
	d.Version = v.Version
	d.AuthScheme = "none"
	result, err := s.ProbeConnectionDraft(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	require.False(t, result.APIKeyVerified)
	list, err := s.Connections(f.ctx, mediaTestTenant, "dev", d.Provider)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.True(t, list[0].HasKey)
	v, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	require.False(t, v.HasKey)
	require.Equal(t, "none", v.AuthScheme)
	require.NotEqual(t, d.Version, v.Version)
	_, err = s.ConnectionCatalog(f.ctx, mediaTestTenant, "dev", agent.BindingScope{Provider: d.Provider, ConnectionUUID: v.UUID, Modality: "image"}, true)
	require.NoError(t, err)
	require.GreaterOrEqual(t, requests.Load(), int64(2))
	d.Version = v.Version
	d.AuthScheme = "bearer"
	_, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	requireMediaCode(t, err, "AI_CONNECTION_KEY_REQUIRED")
	for _, scheme := range []string{"custom", "none"} {
		d.AuthScheme = scheme
		d.APIKey = "fixture-key"
		_, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
		requireMediaCode(t, err, "AI_MODEL_CONFIGURATION_INVALID")
	}
	d.Provider, d.APIKey = "openai", ""
	_, err = s.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	requireMediaCode(t, err, "AI_MODEL_CONFIGURATION_INVALID")
}

// A later rejection invalidates just that trial kind. A changed gateway invalidates
// the discovery cache and all verification records even for the same native ID.
func TestProtocolTrialRejectionAndGatewayChange(t *testing.T) {
	f := newMediaFixture(t)
	var calls, otherCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		n := calls.Add(1)
		if r.URL.Path != "/v1/images/edits" || r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		if n >= 3 {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte(`{"error":{"message":"private fixture details"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
	}))
	t.Cleanup(srv.Close)
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherCalls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer new-key" {
			t.Error("unexpected request after gateway change")
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
	}))
	t.Cleanup(next.Close)
	d := agent.ConnectionDraft{Provider: "openai", APIKey: "fixture", Policy: protocol.DefaultConnection("test"), BaseURL: srv.URL}
	view, in := fixtureConnection(t, f, d, "image")
	in.Policy = fixturePolicy(protocol.EditMultipart)
	in.Policy.Protocol = ""
	settings := f.s.ai.settings
	b, err := settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
	require.NoError(t, err)
	records := func(binding agent.BindingView) map[string]Verification {
		t.Helper()
		latest, err := f.s.ai.BindingVerifications(f.ctx, "dev", []agent.BindingView{binding})
		require.NoError(t, err)
		records := map[string]Verification{}
		for _, record := range latest[b.BindingUUID] {
			records[record.Kind] = record
		}
		return records
	}
	for i, kind := range []string{"image_edit", "multi_reference", "multi_reference"} {
		inputs := fixtureImageInputs(f)
		if kind == "multi_reference" {
			inputs = append(inputs, inputs[1])
		}
		trial := ImageTrial{Env: "dev", ModelKey: b.ModelKey, BindingUUID: b.BindingUUID, ConfigDigest: b.ConfigDigest, Kind: kind, Inputs: inputs, ConfirmCost: true, IdempotencyKey: uuid.NewString()}
		task, err := f.s.SubmitImageTrial(f.ctx, trial)
		require.NoError(t, err)
		f.consume(t, f.s)
		replay, err := f.s.SubmitImageTrial(f.ctx, trial)
		require.NoError(t, err)
		require.Equal(t, task.TaskUUID, replay.TaskUUID)
		require.EqualValues(t, i+1, calls.Load())
		results := records(b)
		require.True(t, results["image_edit"].Verified)
		require.NotContains(t, results, "text_to_image")
		result := results[kind]
		require.Equal(t, protocol.EditMultipart, result.Protocol)
		require.Equal(t, task.TaskUUID, result.TaskUUID)
		if i < 2 {
			require.True(t, result.Verified)
			require.Equal(t, http.StatusOK, result.HTTPStatus)
		} else {
			require.False(t, result.Verified)
			require.Equal(t, "failed", result.Status)
			require.Equal(t, "AI_PROVIDER_REJECTED", result.ErrorCode)
			require.Equal(t, http.StatusUnsupportedMediaType, result.HTTPStatus)
			payload, err := json.Marshal([]any{results, replay})
			require.NoError(t, err)
			require.NotContains(t, string(payload), "private fixture details")
		}
	}
	d.UUID, d.Version, d.APIKey, d.BaseURL = view.UUID, view.Version, "new-key", next.URL
	_, err = settings.SaveConnection(f.ctx, mediaTestTenant, "dev", d)
	require.NoError(t, err)
	ws, err := settings.ConnectionCatalog(f.ctx, mediaTestTenant, "dev", in.BindingScope, false)
	require.NoError(t, err)
	require.Empty(t, ws.Models)
	require.Len(t, ws.Bindings, 1)
	require.False(t, ws.Bindings[0].Discovered)
	require.NotEqual(t, b.ConfigDigest, ws.Bindings[0].ConfigDigest)
	input := MediaSubmitInput{Capability: catalog.ImageGeneration, ModelKey: b.ModelKey, Inputs: fixtureImageInputs(f), IdempotencyKey: uuid.NewString()}
	_, err = f.s.Submit(f.ctx, input)
	requireMediaCode(t, err, "AI_MODEL_NOT_IN_ONLINE_CATALOG")
	require.Zero(t, otherCalls.Load())
	ws, err = settings.ConnectionCatalog(f.ctx, mediaTestTenant, "dev", in.BindingScope, true)
	require.NoError(t, err)
	require.True(t, ws.Bindings[0].Discovered)
	results := records(ws.Bindings[0])
	require.Len(t, results, 2)
	for _, record := range results {
		require.False(t, record.Verified)
		require.Equal(t, "stale", record.Status)
	}
	require.EqualValues(t, 1, otherCalls.Load())
	require.EqualValues(t, 3, calls.Load())
}

func TestProtocolQualifiedSelectorIsolatesBrokenPeer(t *testing.T) {
	f := newMediaFixture(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"id": protocolTestModel}}})
			return
		}
		calls.Add(1)
		if r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer first" {
			t.Error("did not select the first connection")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": base64.StdEncoding.EncodeToString(f.png)}}})
	}))
	t.Cleanup(srv.Close)
	var keys []agent.BindingView
	for i, secret := range []string{"first", "second"} {
		d := agent.ConnectionDraft{Provider: "openai", Primary: i == 0, APIKey: secret, BaseURL: srv.URL, Policy: protocol.DefaultConnection(secret + " gateway")}
		_, in := fixtureConnection(t, f, d, "image")
		in.Policy = protocol.Policy{Protocol: protocol.Generate}
		b, err := f.s.ai.settings.SaveBinding(f.ctx, mediaTestTenant, "dev", in)
		require.NoError(t, err)
		keys = append(keys, b)
	}
	// Valid JSON with an invalid policy shape simulates an incompatible imported declaration.
	require.NoError(t, f.db.Model(&m.ModelBinding{}).Where("tenant_uuid = ? AND uuid = ?", mediaTestTenant, keys[1].BindingUUID).
		Update("policy", datatypes.JSON("[]")).Error)
	items, err := f.s.ai.ListMediaModels(f.ctx, "dev", mediaTestTenant, "openai", "", catalog.ImageGeneration)
	require.NoError(t, err)
	var seen int
	for _, item := range items {
		if item.Model == protocolTestModel {
			seen++
			require.True(t, item.Configured)
			switch item.ModelKey {
			case keys[0].ModelKey:
				require.True(t, item.Available, item.ReasonCode)
			case keys[1].ModelKey:
				require.False(t, item.Available)
				require.Equal(t, "AI_MODEL_CONFIGURATION_INVALID", item.ReasonCode)
			default:
				t.Fatal("unexpected unqualified entry")
			}
		}
	}
	require.Equal(t, 2, seen)
	input := MediaSubmitInput{Capability: catalog.ImageGeneration, ModelKey: "openai/" + protocolTestModel, Inputs: fixtureImageInputs(f)[:1], IdempotencyKey: uuid.NewString()}
	_, err = f.s.Submit(f.ctx, input)
	requireMediaCode(t, err, "AI_MODEL_CONNECTION_AMBIGUOUS")
	input.ModelKey = keys[1].ModelKey
	_, err = f.s.Submit(f.ctx, input)
	requireMediaCode(t, err, "AI_MODEL_CONFIGURATION_INVALID")
	input.ModelKey = keys[0].ModelKey
	task, err := f.s.Submit(f.ctx, input)
	require.NoError(t, err)
	f.consume(t, f.s)
	done, err := f.s.Get(f.ctx, task.TaskUUID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Status, done.ErrorCode)
	require.EqualValues(t, 1, calls.Load())
}
