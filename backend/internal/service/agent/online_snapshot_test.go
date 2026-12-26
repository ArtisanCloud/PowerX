package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func expireTestCatalog(t *testing.T, s *AgentSettingService) {
	t.Helper()
	ctx := context.Background()
	row, err := s.settingRepo.GetByTenantAndKey(ctx, onlineTestTenant, onlineCatalogKey("dev", "openai", ""))
	require.NoError(t, err)
	snapshot, err := decodeOnlineCatalog(row)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	snapshot.UpdatedAt = time.Now().UTC().Add(-catalogRefreshAfter - time.Minute).Format(time.RFC3339)
	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)
	row.ValueJSON = datatypes.JSON(raw)
	require.NoError(t, s.settingRepo.Upsert(ctx, row))
}

func TestOnlineSnapshotExpiryAndFailurePolicy(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429, 502, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s, _ := onlineCatalogFixture(t)
			ctx, tenant := context.Background(), onlineTestTenant
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					fmt.Fprint(w, `{"data":[{"id":"vendor/one"}]}`)
					return
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"data":[{"id":"vendor/two"}]}`)
			}))
			t.Cleanup(server.Close)
			savedOnlineCredential(t, s, tenant, "dev", "openai", server.URL+"/v1")
			read := func() (*TenantModelCatalog, error) {
				return s.ModelCatalogForTenant(ctx, "dev", &tenant, "llm", "openai", "", "")
			}
			fresh, err := read()
			require.NoError(t, err)
			require.Equal(t, []string{"vendor/one"}, fresh.Models)
			require.False(t, fresh.Stale)
			expireTestCatalog(t, s)
			view, err := read()
			require.EqualValues(t, 2, calls.Load())
			switch status {
			case 401, 403, 404:
				require.Error(t, err)
				require.Nil(t, view, "credentials and configuration failures do not grant fallback")
			case 429, 502:
				require.NoError(t, err)
				require.Equal(t, []string{"vendor/one"}, view.Models)
				require.True(t, view.Stale)
				require.Equal(t, "AI_MODEL_DISCOVERY_UPSTREAM_FAILED", view.RefreshError)
				cached, err := read()
				require.NoError(t, err)
				require.True(t, cached.Stale)
				require.EqualValues(t, 2, calls.Load(), "do not hammer the gateway during a transient failure")
				_, err = s.SyncOnlineModels(ctx, tenant, OnlineModelSyncRequest{Provider: "openai", Env: "dev", Action: "refresh"})
				require.Error(t, err)
				require.EqualValues(t, 3, calls.Load(), "explicit refresh bypasses cooldown")
			case 200:
				require.NoError(t, err)
				require.Equal(t, []string{"vendor/two"}, view.Models)
				require.False(t, view.Stale)
			}
		})
	}
}

func TestOnlineSnapshotColdReadsShareOneRequest(t *testing.T) {
	s, _ := onlineCatalogFixture(t)
	ctx, tenant := context.Background(), onlineTestTenant
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
		fmt.Fprint(w, `{"data":[{"id":"vendor/one"}]}`)
	}))
	t.Cleanup(server.Close)
	savedOnlineCredential(t, s, tenant, "dev", "openai", server.URL+"/v1")
	var group sync.WaitGroup
	var views [5]*TenantModelCatalog
	var errs [5]error
	for i := range views {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			views[i], errs[i] = s.ModelCatalogForTenant(ctx, "dev", &tenant, "llm", "openai", "", "")
		}(i)
	}
	group.Wait()
	for i, err := range errs {
		require.NoError(t, err)
		require.Equal(t, "vendor/one", views[i].Items[0].ID)
		views[i].Items[0].ID = "private copy"
	}
	require.EqualValues(t, 1, calls.Load())
}
