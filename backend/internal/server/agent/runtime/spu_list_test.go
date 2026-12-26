package runtime

import (
	"context"
	"fmt"
	"strings"
	"testing"

	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	"github.com/ArtisanCloud/PowerX/internal/service/agent_run"
	"github.com/ArtisanCloud/PowerX/pkg/corex/agent/evidence"
	r "github.com/ArtisanCloud/PowerX/pkg/corex/agent/routing"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestSPUListBusinessReplyIntegrity(t *testing.T) {
	id := uuid.New()
	run := routing.Run{Scope: routing.Scope{Tenant: uuid.New()}, ID: id, Revision: businessRevision(id)}
	scope := agent_run.Snapshot{TenantUUID: run.Tenant.String(), RunID: id.String()}
	var ten []r.Product
	for i := range 10 {
		ten = append(ten, r.Product{Name: strings.Repeat("茶", 240) + "<img src=x>", Code: fmt.Sprintf("TEST-%03d", i),
			Status: "published", Updated: fmt.Sprintf("2026-12-%02dT19:12:35.777Z", 20-i)})
	}
	for _, page := range []r.Products{
		{Total: 23, Items: ten}, {Total: 23, CountOnly: true, Items: []r.Product{}}, {Items: []r.Product{}},
	} {
		ctx := evidence.WithLedger(context.Background())
		p := routing.Projection{Goal: "goal_01", Status: "completed", Reason: "routing.receipt_verified", Value: "商品列表", Products: &page}
		out, err := businessReply(ctx, run, []routing.Projection{p})
		require.NoError(t, err)
		require.Equal(t, "completed", out.Metadata["outcome"])
		summary := out.Metadata["routing"].([]routing.Projection)
		require.Nil(t, summary[0].Products)
		report := out.Data["response_envelope"].(map[string]any)
		raw, content, err := restoreBusinessReply(ctx, scope, out, report)
		require.NoError(t, err)
		view, err := r.DecodeBusinessReply(raw)
		require.NoError(t, err)
		require.Equal(t, &page, view.Items[0].Products)
		if page.Total == 0 {
			require.Equal(t, "当前可查看的商品有 0 件。", content)
		} else {
			require.Contains(t, content, fmt.Sprintf("%d 件商品", page.Total))
		}
		require.NotContains(t, content, "1 项")
		if len(page.Items) > 0 {
			require.Contains(t, content, "TEST-009")
			require.Contains(t, content, "按最近更新时间")
		} else {
			require.NotContains(t, content, "TEST-")
		}
		page.Total++
		_, _, err = restoreBusinessReply(ctx, scope, out, report)
		require.Error(t, err)
	}
}

func TestSPUListUnverifiedIsNotEmpty(t *testing.T) {
	bad := businessGuidance(routing.Projection{Goal: "goal_01", Status: "unknown", Reason: "routing.spu_list_unverified"})
	require.Equal(t, "productListUnverified", bad.Kind)
	outcome, _ := r.BusinessOutcome([]r.BusinessReplyItem{bad.BusinessReplyItem})
	require.Equal(t, "unknown", outcome)
	require.NotContains(t, bad.Text, "0 件")
	require.NotContains(t, bad.Text, "不要重复提交")
	require.Nil(t, bad.Products)
}
