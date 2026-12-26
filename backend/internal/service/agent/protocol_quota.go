package agent

import (
	"context"
	"strings"

	dbmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/server/ai/protocol"
	hub "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent_model_hub"
	"github.com/ArtisanCloud/PowerX/pkg/dto"
)

type QuotaTarget struct {
	ID   string `json:"uuid"`
	Name string `json:"name"`
}

func (s *AgentSettingService) QuotaTargets(ctx context.Context, tenant, env string) ([]QuotaTarget, error) {
	rows, err := hub.NewProviderProfileRepository(s.db).QuotaTargets(ctx, dbmodel.CanonicalAIEnvironment(env), tenant)
	if err != nil {
		return nil, syncError(503, "AI_QUOTA_UNAVAILABLE")
	}
	targets := make([]QuotaTarget, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, QuotaTarget{ID: row.UUID.String(), Name: row.Name})
	}
	return targets, nil
}

// QuotaGate reads the same monthly ledgers as the cost console. Provider profiles are
// explicitly linked, never inferred from a display name or a model prefix.
type QuotaGate struct {
	denied   map[string]string
	profiles map[string]bool
}

func (s *AgentSettingService) LoadQuotaGate(ctx context.Context, tenant, env string, checkProfiles bool) (QuotaGate, error) {
	var gate QuotaGate
	rows, err := hub.NewCostQuotaLedgerRepository(s.db).ListByTenant(ctx, dbmodel.CanonicalAIEnvironment(env), tenant, 0)
	if err != nil {
		return gate, syncError(503, "AI_QUOTA_UNAVAILABLE")
	}
	gate.denied = map[string]string{}
	if checkProfiles {
		targets, err := s.QuotaTargets(ctx, tenant, env)
		if err != nil {
			return gate, err
		}
		gate.profiles = map[string]bool{}
		for _, p := range targets {
			gate.profiles[p.ID] = true
		}
	}
	for _, r := range rows {
		if r.BudgetPeriod != "monthly" {
			continue
		}
		id := ""
		if r.ProviderProfileID != nil {
			id = r.ProviderProfileID.String()
		}
		if r.QuotaLimit > 0 && r.UsageActual >= r.QuotaLimit {
			gate.denied[id] = "AI_QUOTA_EXHAUSTED"
		}
		action, _ := r.EnforcementState["action"].(string)
		switch strings.ToLower(strings.TrimSpace(action)) {
		case "disable", "disabled":
			gate.denied[id] = "AI_QUOTA_DISABLED"
		case "throttle":
			gate.denied[id] = "AI_QUOTA_THROTTLED"
		case "degrade":
			gate.denied[id] = "AI_QUOTA_DEGRADATION_REQUIRED"
		}
	}
	return gate, nil
}
func (g QuotaGate) Check(plan *protocol.Execution) error {
	id := ""
	if plan != nil {
		id = plan.QuotaProfileID
	}
	if id != "" && !g.profiles[id] {
		return syncError(409, "AI_QUOTA_SCOPE_UNAVAILABLE")
	}
	reason := g.denied[""]
	if reason == "" {
		reason = g.denied[id]
	}
	if reason == "" {
		return nil
	}
	return &dto.AppError{HTTPCode: 429, Code: reason, Message: reason}
}
func (s *AgentSettingService) CheckModelQuota(ctx context.Context, tenant, env string, plan *protocol.Execution) error {
	gate, err := s.LoadQuotaGate(ctx, tenant, env, plan != nil && plan.QuotaProfileID != "")
	if err != nil {
		return err
	}
	return gate.Check(plan)
}
