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
		return reply.Body, nil
	}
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
