package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	agentmodel "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestT011E2SameQuestion(t *testing.T) {
	for _, mode := range []string{"empty", "revoked", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var scope uuid.UUID
			var version string
			var reads []uuid.UUID
			respond := dualSPUResponse(t, uuid.New(), func() (uuid.UUID, string, int) { return scope, version, 0 })
			db, ctx, run, router, runtime := statusFixture(t, tenantA, uuid.NewString(), "sha256:"+strings.Repeat("a", 64), func(req plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
				if filepath.Base(req.Path) == "read" {
					var fields struct {
						Operation uuid.UUID `json:"operation_uuid"`
					}
					require.NoError(t, json.Unmarshal(req.Body, &fields))
					require.NotEqual(t, uuid.Nil, fields.Operation)
					reads = append(reads, fields.Operation)
					if mode == "timeout" {
						return nil, context.DeadlineExceeded
					}
				}
				return respond(req)
			})
			upgradeSPU(t, db, runtime)
			scope, version = approveList(t, runtime.principal, []string{})
			runtime.calls = nil
			run.ID, run.Message, run.Revision = uuid.New(), uuid.New(), uuid.New()
			choose := func(context.Context, string, []routing.Candidate) ([]byte, error) {
				return []byte(fmt.Sprintf(`{"goals":[{"routes":[%q],"inputs":{}}]}`, spu.ListRoute)), nil
			}
			plan, handled, err := router.PlanSession(ctx, run, routing.Request{Text: "请列出最近更新的十件商品"}, choose)
			require.NoError(t, err)
			require.True(t, handled)
			require.Equal(t, "selected", plan.Goals[0].Outcome)
			if mode == "revoked" {
				change := db.Model(&agentmodel.AgentCapabilityGrant{}).Where("capability_id = ?", spu.ListRead).Update("status", "disabled")
				require.NoError(t, change.Error)
				require.Positive(t, change.RowsAffected)
			}
			p, err := router.ExecuteForReply(ctx, run, plan.ID, plan.Goals[0].ID)
			require.NoError(t, err)
			switch mode {
			case "empty":
				require.Equal(t, "completed", p.Status)
				require.NotNil(t, p.Products)
				require.Zero(t, p.Products.Total)
			case "timeout":
				require.Equal(t, "routing.spu_list_unverified", p.Reason)
				require.Nil(t, p.Products)
			case "revoked":
				require.Equal(t, "routing.revoked", p.Reason)
				require.Nil(t, p.Products)
			}
			for i := 0; i < 2; i++ {
				states, err := router.Current(ctx, run, plan.ID)
				require.NoError(t, err)
				require.Equal(t, []routing.Projection{p}, states)
				history, err := router.History(ctx, run, plan.ID, 0)
				require.NoError(t, err)
				require.Equal(t, p, history[len(history)-1].Projection)
			}
			switch mode {
			case "revoked":
				require.Empty(t, reads)
			case "timeout":
				// 只读传输层在同一委托有效期内允许一次原操作恢复。
				require.Len(t, reads, 2)
				require.Equal(t, reads[0], reads[1])
			default:
				require.Len(t, reads, 1)
			}
		})
	}
}
