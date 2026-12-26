package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	spu "github.com/ArtisanCloud/PowerX/internal/contract/spustatus"
	routing "github.com/ArtisanCloud/PowerX/internal/service/agent_routing"
	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	"github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestSPUStatusRealRouter runs with the companion ecommerce test overlay.
// The verified job-local test binary speaks JSON on private pipes 3 and 4.
// No host config, environment credentials or production storage are passed.
func TestSPUStatusRealRouter(t *testing.T) {
	key := uuid.NewString()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	dir := t.TempDir()
	path := filepath.Join(os.TempDir(), "spu-router.test")
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular())
	require.Equal(t, os.FileMode(0500), info.Mode().Perm())
	binary, err := os.Open(path)
	require.NoError(t, err)
	digest := sha256.New()
	_, err = io.Copy(digest, binary)
	require.NoError(t, err)
	require.NoError(t, binary.Close())
	require.Equal(t, os.Getenv("POWERX_FIXTURE_DIGEST"), hex.EncodeToString(digest.Sum(nil)))
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestCoreSPUWire$", "-test.timeout=85s")
	cmd.Dir = dir
	cmd.Env = []string{"TMPDIR=" + dir, "HOME=" + dir, "GOTRACEBACK=single"}
	requests, write, err := os.Pipe()
	require.NoError(t, err)
	read, responses, err := os.Pipe()
	require.NoError(t, err)
	cmd.ExtraFiles = []*os.File{requests, responses}
	require.NoError(t, cmd.Start())
	require.NoError(t, requests.Close())
	require.NoError(t, responses.Close())
	t.Cleanup(func() {
		_ = write.Close()
		_ = read.Close()
		require.NoError(t, cmd.Wait())
	})
	enc, dec := json.NewEncoder(write), json.NewDecoder(io.LimitReader(read, 1<<20))
	require.NoError(t, enc.Encode(key))
	var ready string
	require.NoError(t, dec.Decode(&ready))
	require.Equal(t, "ready", ready)
	var lost []byte
	var recoverRead bool
	request := func(in plugin_mgr.PinnedHTTPRequest) ([]byte, error) {
		err := enc.Encode(struct {
			Path, Bearer string
			Body         []byte
		}{in.Path, in.Headers["Authorization"], in.Body})
		if err != nil {
			return nil, err
		}
		var reply struct {
			Status int
			Body   []byte
		}
		if err := dec.Decode(&reply); err != nil {
			return nil, err
		}
		t.Logf("ecommerce %s %s %d", in.Method, in.Path, reply.Status)
		if reply.Status != 200 {
			return nil, errors.New("plugin rejected signed request")
		}
		if recoverRead && strings.HasSuffix(in.Path, "/spu-list/read") {
			if lost == nil {
				lost = reply.Body
				return nil, io.ErrUnexpectedEOF
			}
			require.JSONEq(t, string(lost), string(reply.Body), "repeat operation must recover the original receipt")
			recoverRead = false
		}
		return reply.Body, nil
	}
	if os.Getenv("POWERX_FIXTURE_VERSION") == spu.ListVersion {
		const a = "00000000-0000-4000-8000-000000000101"
		const b = "00000000-0000-4000-8000-000000000102"
		const foreign = "00000000-0000-4000-8000-000000000103"
		for _, tenant := range []string{tenantA, tenantB} {
			t.Run("dual_"+tenant, func(t *testing.T) {
				db, ctx, run, router, runtime := statusFixture(t, tenant, key, "sha256:"+os.Getenv("POWERX_FIXTURE_DIGEST"), request)
				upgradeSPU(t, db, runtime)
				approveList(t, runtime.principal, []string{a, b, foreign})
				status := "草稿"
				total := int64(2)
				if tenant == tenantB {
					status, total = "审核中", 1
				}
				queryStatus(t, ctx, router, run, runtime, "PX-DEMO-001", status, true)
				lost, recoverRead = nil, true
				turn, plan, result := listTurn(t, ctx, router, run, runtime, "目前我们最新的有多少个商品，给我前十个就行", "{}")
				require.Equal(t, "routing.receipt_verified", result.Reason)
				require.False(t, recoverRead)
				require.NotNil(t, result.Products)
				require.Equal(t, total, result.Products.Total)
				require.Len(t, result.Products.Items, int(total))
				require.Equal(t, "PX-DEMO-001", result.Products.Items[0].Code)
				if tenant == tenantA {
					require.Equal(t, "PX-DEMO-0010", result.Products.Items[1].Code)
				} else {
					require.Equal(t, "reviewing", result.Products.Items[0].Status)
				}
				again, err := router.Execute(ctx, turn, plan, result.Goal)
				require.NoError(t, err)
				require.Equal(t, result, again)
				require.Equal(t, []string{"prepare", "inspect", "prepare", "inspect", "read", "read"}, runtime.calls)
				_, _, count := listTurn(t, ctx, router, run, runtime, "商品一共有多少件？", "{}")
				require.NotNil(t, count.Products)
				require.Equal(t, total, count.Products.Total)
				require.Empty(t, count.Products.Items)
				require.True(t, count.Products.CountOnly)
				_, _, top := listTurn(t, ctx, router, run, runtime, "最近更新的一个商品", "{}")
				require.NotNil(t, top.Products)
				require.Equal(t, total, top.Products.Total)
				require.Len(t, top.Products.Items, 1)
				approveList(t, runtime.principal, []string{})
				_, _, empty := listTurn(t, ctx, router, run, runtime, "商品列表", "{}")
				require.NotNil(t, empty.Products)
				require.Zero(t, empty.Products.Total)
				require.Empty(t, empty.Products.Items)
				_, err = router.Current(ctx, turn, plan)
				require.Error(t, err)
			})
		}
		return
	}
	require.Contains(t, []string{"", spu.Version}, os.Getenv("POWERX_FIXTURE_VERSION"))
	for _, tc := range []struct {
		name, tenant, code, want string
		text                     bool
	}{
		{"tenant_A_draft", tenantA, "PX-DEMO-001", "草稿", true},
		{"tenant_A_published", tenantA, "PX-DEMO-0010", "已发布", false},
		{"tenant_B_reviewing", tenantB, "PX-DEMO-001", "审核中", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, ctx, run, router, runtime := statusFixture(t, tc.tenant, key, "sha256:"+os.Getenv("POWERX_FIXTURE_DIGEST"), request)
			require.NotNil(t, db)
			queryStatus(t, ctx, router, run, runtime, tc.code, tc.want, tc.text)
			t.Logf("display %s, one read including replay", tc.want)
			statusDialogue(t, db, ctx, run, router, runtime, tc.code, tc.want, tc.text)
			if tc.name == "tenant_A_draft" {
				statusDialogue(t, db, ctx, run, router, runtime, tc.code, tc.want, false)
			}
			var tasks []m.RoutingTask
			require.NoError(t, db.Where("status = ?", "completed").Find(&tasks).Error)
			expected := 2
			if tc.name == "tenant_A_draft" {
				expected++
			}
			require.Len(t, tasks, expected)
			operations, receipts := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
			for _, task := range tasks {
				var data struct{ Receipt routing.Receipt }
				require.NoError(t, json.Unmarshal(task.Receipt, &data))
				require.NotNil(t, task.Operation)
				require.Equal(t, *task.Operation, data.Receipt.Operation)
				require.NotEqual(t, uuid.Nil, data.Receipt.Ref)
				require.False(t, operations[*task.Operation])
				require.False(t, receipts[data.Receipt.Ref])
				operations[*task.Operation], receipts[data.Receipt.Ref] = true, true
			}
			if tc.tenant == tenantB {
				// Even a Core approval for this code cannot access tenant A's published row.
				runtime.calls = nil
				run.ID, run.Revision, run.Message = uuid.New(), uuid.New(), uuid.New()
				plan, handled, err := router.Plan(ctx, run, routing.Request{Action: &routing.Action{ID: spu.Action, Inputs: map[string]any{"spu_code": "PX-DEMO-0010"}}}, nil)
				require.NoError(t, err)
				require.True(t, handled)
				require.Equal(t, "blocked", plan.Goals[0].Outcome)
				require.Equal(t, []string{"prepare", "inspect"}, runtime.calls)
				current, err := router.Current(ctx, run, plan.ID)
				require.NoError(t, err)
				require.Empty(t, current[0].Value)
				t.Logf("foreign row rejected, read=0")
			}
		})
	}
}
