package agent

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ArtisanCloud/PowerX/internal/server/agent/catalog"
	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/drivers/config"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	repository "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/ai"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
	"gorm.io/gorm"
)

// CheckLegacyChat restricts the old Chat Completions route to its own
// managed primary connection. A Responses model needs an explicit binding.
func (s *AgentSettingService) CheckLegacyChat(ctx context.Context, tenant, env, provider string) error {
	provider = catalog.GetGlobalAIRegister().CanonicalProvider(provider)
	if !supportedConnection(provider) {
		return nil
	}
	name, err := credName(tenant, env, provider, PrimaryConnectionUUID(tenant, env, provider))
	if err != nil {
		return err
	}
	cred, err := s.credRepo.FindByEquivalentScopeNameProvider(ctx, env, &tenant, name, provider)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return syncError(503, "AI_DEPENDENCY_UNAVAILABLE")
	}
	if cred.Data[policyField] == nil {
		return nil
	}
	view, err := describeConnection(tenant, cred)
	if err != nil {
		return err
	}
	if !view.Policy.Enabled {
		return syncError(409, "AI_CONNECTION_DISABLED")
	}
	if !slices.Contains(view.Policy.Allowed, protocol.Chat) {
		return syncError(409, "AI_PROTOCOL_NOT_ALLOWED")
	}
	return s.CheckModelQuota(ctx, tenant, env, &protocol.Execution{QuotaProfileID: view.Policy.QuotaProfileID})
}

// ExplicitModel resolves a connection-qualified key without contacting a different
// gateway. An unbound legacy default may continue through the legacy resolver.
func (s *AgentSettingService) ExplicitModel(ctx context.Context, tenant, env, provider, modality, suffix string) (*catalog.MediaModel, string, error) {
	provider = catalog.GetGlobalAIRegister().CanonicalProvider(provider)
	if !supportedConnection(provider) {
		return nil, suffix, nil
	}
	env = dbmodel.CanonicalAIEnvironment(env)
	primary := PrimaryConnectionUUID(tenant, env, provider)
	requested := primary
	native := suffix
	qualified := strings.HasPrefix(suffix, ConnectionMarker)
	if qualified {
		var ok bool
		requested, native, ok = strings.Cut(strings.TrimPrefix(suffix, ConnectionMarker), "/")
		if !ok || native == "" || strings.HasPrefix(native, ConnectionMarker) {
			return nil, "", syncError(422, "AI_MODEL_KEY_INVALID")
		}
	}
	connection := ""
	if qualified {
		if _, err := credName(tenant, env, provider, requested); err != nil {
			return nil, "", syncError(422, "AI_MODEL_KEY_INVALID")
		}
		connection = requested
	}
	app, id := splitAppModel(catalog.GetGlobalAIRegister(), provider, native)
	if id == "" || ConnectionKey(provider, "", app, id) != provider+"/"+native {
		return nil, "", syncError(422, "AI_MODEL_KEY_INVALID")
	}
	rows, err := repository.NewModelBindingRepository(s.db).BySelector(ctx, tenant, env, provider, connection, app, modality, id)
	if err != nil {
		return nil, "", err
	}
	if len(rows) > 1 || (len(rows) == 1 && rows[0].ConnectionUUID != requested) {
		return nil, "", syncError(409, "AI_MODEL_CONNECTION_AMBIGUOUS")
	}
	if len(rows) == 0 {
		if requested != primary {
			return nil, "", syncError(409, "AI_MODEL_NOT_CONFIGURED")
		}
		if modality == "llm" {
			if err := s.CheckLegacyChat(ctx, tenant, env, provider); err != nil {
				return nil, "", err
			}
		}
		return nil, native, nil
	}
	models, err := s.resolveBindingRows(ctx, tenant, env, app, modality, rows)
	if err != nil {
		return nil, "", err
	}
	if len(models) != 1 {
		return nil, "", syncError(409, "AI_MODEL_NOT_CONFIGURED")
	}
	found := &models[0]
	if found.BindingError != "" {
		return nil, "", syncError(409, found.BindingError)
	}
	found.QualifiedKey = provider + "/" + suffix
	return found, native, nil
}

func (s *AgentSettingService) TextConfig(ctx context.Context, tenant, env string, model *catalog.MediaModel, params map[string]any) (*config.ModelConfig, error) {
	op := model.Model.Operations["text_generation"]
	values := map[string]any{}
	for k, v := range model.Model.Defaults {
		values[k] = v
	}
	for k, v := range params {
		values[k] = v
	}
	if field, reason := catalog.ValidateMediaParameters(op, values); reason != "" {
		return nil, &dto.AppError{HTTPCode: 422, Code: "AI_PARAMETER_INVALID", Message: "AI_PARAMETER_INVALID", Details: map[string]any{"parameter": field, "reason": reason}}
	}
	if err := s.CheckModelQuota(ctx, tenant, env, model.Binding); err != nil {
		return nil, err
	}
	mc, err := s.ConfigForExecution(ctx, tenant, env, model.Binding)
	if err != nil {
		return nil, err
	}
	mc.Temperature, mc.TemperatureSet = asFloat64(values["temperature"])
	top, set := asFloat64(values["top_p"])
	mc.TopP, mc.TopPSet = float32(top), set
	mc.MaxTokens, _ = asInt(values["max_tokens"])
	return mc, nil
}
