package plugininstall

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ArtisanCloud/PowerX/internal/service/event_fabric/task_queue"
	core "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	pm "github.com/ArtisanCloud/PowerX/pkg/plugin_mgr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func stageForTest(t *testing.T, inbox, id string) (string, StagedPackage) {
	t.Helper()
	require.NoError(t, os.Chmod(inbox, 0700))
	file := filepath.Join(inbox, id+".tar.gz")
	data := []byte("approved-package")
	require.NoError(t, os.WriteFile(file, data, 0400))
	return file, StagedPackage{SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Bytes: int64(len(data))}
}

func TestStagedPackageSnapshotIsBoundedAndImmutable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir, id := t.TempDir(), uuid.NewString()
	file, approved := stageForTest(t, dir, id)
	_, err := stagedSnapshot(ctx, "", id, approved)
	require.ErrorContains(t, err, "PLUGIN_INSTALL_INBOX_DISABLED")
	_, err = stagedSnapshot(ctx, dir, uuid.NewString(), approved)
	require.ErrorContains(t, err, "PLUGIN_INSTALL_STAGED_PACKAGE_NOT_FOUND")
	for _, invalid := range []StagedPackage{
		{approved.SHA256, 0}, {approved.SHA256, MaxSourceBytes + 1},
		{strings.Repeat("a", 64), approved.Bytes}, {strings.Repeat("g", 64), approved.Bytes},
		{strings.ToUpper(approved.SHA256), approved.Bytes}, {approved.SHA256, approved.Bytes + 1},
	} {
		_, err := stagedSnapshot(ctx, dir, id, invalid)
		require.Error(t, err)
	}
	_, err = stagedSnapshot(ctx, dir, "../"+id, approved)
	require.Error(t, err)
	snapshot, err := stagedSnapshot(ctx, dir, id, approved)
	require.NoError(t, err)
	defer snapshot.Close()
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.WriteFile(file, []byte("replaced-package"), 0400))
	got, err := io.ReadAll(snapshot)
	require.NoError(t, err)
	require.Equal(t, "approved-package", string(got))
	_, err = stagedSnapshot(ctx, dir, id, approved)
	require.ErrorContains(t, err, "MISMATCH")
	require.NoError(t, os.Remove(file))
	_, approved = stageForTest(t, dir, id)
	cancel()
	_, err = stagedSnapshot(ctx, dir, id, approved)
	require.ErrorIs(t, err, context.Canceled)
}

func TestStagedPackageRejectsLinksAndUnsafeModes(t *testing.T) {
	for _, bad := range []string{"hardlink", "symlink", "parent", "public", "writable", "directory"} {
		t.Run(bad, func(t *testing.T) {
			dir, id := t.TempDir(), uuid.NewString()
			file, pkg := stageForTest(t, dir, id)
			switch bad {
			case "hardlink":
				require.NoError(t, os.Link(file, file+".copy"))
			case "symlink":
				require.NoError(t, os.Rename(file, file+".other"))
				require.NoError(t, os.Symlink(file+".other", file))
			case "parent":
				link := filepath.Join(t.TempDir(), "inbox")
				require.NoError(t, os.Symlink(dir, link))
				dir = link
			case "public":
				require.NoError(t, os.Chmod(dir, 0755))
			case "writable":
				require.NoError(t, os.Chmod(file, 0600))
			case "directory":
				require.NoError(t, os.Remove(file))
				require.NoError(t, os.Mkdir(file, 0700))
			}
			_, err := stagedSnapshot(context.Background(), dir, id, pkg)
			require.ErrorContains(t, err, "INBOX_UNSAFE")
		})
	}
}

func TestStagedPackageRequiresLiveRootAndOriginalTask(t *testing.T) {
	previous := core.PowerXSchema
	core.PowerXSchema = "main"
	t.Cleanup(func() { core.PowerXSchema = previous })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	// 仅覆盖安装意图和权限复核。打开快照不得写 TaskBus，也不启动 worker。
	require.NoError(t, db.Exec(`CREATE TABLE plugin_installations (
		id INTEGER PRIMARY KEY, uuid TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME,
		tenant_uuid TEXT, actor_id INTEGER, actor_uuid TEXT, request_id TEXT, instance_id TEXT,
		request_digest TEXT, private_request BLOB, source_kind TEXT, source_digest TEXT, source_bytes INTEGER,
		plugin_id TEXT, version TEXT, installed_revision TEXT, status TEXT, phase TEXT, revision INTEGER,
		error_code TEXT, failure_details JSON, completed_at DATETIME)`).Error)
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX uk_plugin_install_request ON plugin_installations(tenant_uuid,actor_id,request_id)").Error)
	require.NoError(t, db.Exec("CREATE TABLE "+core.TableEventTaskHistories+" (id INTEGER PRIMARY KEY)").Error)
	inbox, tenant, actor := t.TempDir(), uuid.NewString(), uuid.NewString()
	revoked := false
	s, err := NewService(db, Options{
		Root: t.TempDir(), PackageInbox: inbox, InstanceID: "test", Secret: []byte(strings.Repeat("x", 32)),
		Queue: &taskqueue.StreamDriver{}, Manager: &installerStub{},
		Authorize: func(context.Context, string, uint64) error {
			if revoked {
				return problem(403, "REVOKED")
			}
			return nil
		}, Finalize: func(context.Context, string, pm.Plugin) error { return nil },
	})
	require.NoError(t, err)
	as := func(tid, user string, root bool) context.Context {
		ctx := reqctx.WithIsRoot(reqctx.WithTenantUUID(context.Background(), tid), root)
		return reqctx.WithClaims(ctx, &reqctx.CoreXClaims{UserID: 1, UserUUID: user, IsRoot: root, TenantUUID: tid})
	}
	ctx := as(tenant, actor, true)
	in := Input{RequestID: uuid.NewString(), SourceKind: "local", PluginID: testPlugin, Version: "1.0.0"}
	v, err := s.Create(ctx, in)
	require.NoError(t, err)
	_, pkg := stageForTest(t, inbox, v.TaskID)
	for _, other := range []context.Context{as(tenant, actor, false), as(uuid.NewString(), actor, true), as(tenant, uuid.NewString(), true)} {
		_, err := s.OpenStagedPackage(other, v.TaskID, pkg)
		require.Error(t, err)
	}
	revoked = true
	_, err = s.OpenStagedPackage(ctx, v.TaskID, pkg)
	require.ErrorContains(t, err, "REVOKED")
	revoked = false
	reader, err := s.OpenStagedPackage(ctx, v.TaskID, pkg)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	got, err := s.Get(ctx, v.TaskID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_upload", got.Status)
	require.Equal(t, v.Revision, got.Revision)
	_, err = s.Discard(ctx, v.TaskID)
	require.NoError(t, err)
	_, err = s.OpenStagedPackage(ctx, v.TaskID, pkg)
	require.ErrorContains(t, err, "SOURCE_NOT_EXPECTED")
	in.RequestID, in.SHA256 = uuid.NewString(), strings.Repeat("a", 64)
	other, err := s.Create(ctx, in)
	require.NoError(t, err)
	_, _ = stageForTest(t, inbox, other.TaskID)
	_, err = s.OpenStagedPackage(ctx, other.TaskID, pkg)
	require.ErrorContains(t, err, "INTENT_INVALID")
}
