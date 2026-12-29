package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerX/internal/productinfo"
	agent "github.com/ArtisanCloud/PowerX/internal/server/agent/persistence/model"
	"github.com/ArtisanCloud/PowerX/internal/testutil/storagepg"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/database"
	"github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/ai"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const nativeDevBaseline = "2e5d4abe8fdf1514b73d91f42d11b5f6fa582b93"

func TestNativeReleaseFence(t *testing.T) {
	require.Equal(t, "dev", nativeEnv(nativeDevBaseline))
	require.Equal(t, "prod", nativeEnv("076ccfa7c75b2d359b84e330d49c6b2c5d443de7"))
	for _, s := range []string{"", nativeDevBaseline[:8], supportedUpgradeSource, strings.Repeat("a", 40)} {
		require.False(t, nativeSource(s))
	}
}

func TestNativeRoutingUpgradePostgres(t *testing.T) {
	pool := storagepg.Open(t)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableForeignKeyConstraintWhenMigrating: true})
	require.NoError(t, err)
	ctx := context.Background()
	exec := func(sql string) { t.Helper(); require.NoError(t, db.Exec(sql).Error) }
	for _, table := range []string{"iam_user", "iam_tenant", "iam_member", "iam_role", "iam_permission"} {
		exec("CREATE TABLE public." + table + " (id bigserial primary key,is_root boolean)")
	}
	exec("INSERT INTO public.iam_user(is_root) values(true)")
	m := db.Migrator()
	require.NoError(t, m.CreateTable(&agent.AgentCapabilityApproval{}, &ai.MediaTask{}))
	exec("ALTER TABLE public.ai_media_tasks DROP COLUMN binding_uuid, DROP COLUMN config_digest, DROP COLUMN trial_kind, DROP COLUMN protocol_id, DROP COLUMN provider_latency_ms")
	exec("ALTER TABLE public.agent_capability_approvals DROP COLUMN task_digest, DROP COLUMN expires_at, DROP COLUMN consumed_at")
	step := nativeRoutingStep()
	require.ErrorIs(t, step.Apply(ctx, db), gorm.ErrInvalidTransaction)
	r := database.UpgradeRunner{DB: db, ReleaseID: "sha-" + strings.Repeat("f", 40), SourceSHA: nativeDevBaseline, MigrationVersion: step.Checksum, Steps: []database.UpgradeStep{step}, Preflight: func(ctx context.Context, conn *gorm.DB) ([]database.UpgradeBlocker, string, error) {
		return nativePreflight(ctx, conn, nativeDevBaseline, "test", "postgres")
	}}
	blockers, _, err := nativePreflight(ctx, db, nativeDevBaseline, "test", "another")
	require.NoError(t, err)
	require.NotEmpty(t, blockers)
	blockers, _, err = installedUpgradePreflight(ctx, db, nativeDevBaseline, "test")
	require.NoError(t, err)
	require.NotEmpty(t, blockers)
	plan, err := r.Plan(ctx, "plan")
	require.NoError(t, err)
	require.Empty(t, plan.Blockers)
	require.Len(t, plan.Pending, 1)
	require.False(t, m.HasTable(&database.UpgradeRun{}))
	rollback := errors.New("rollback rehearsal")
	err = db.Transaction(func(tx *gorm.DB) error {
		for range 2 {
			if err := step.Apply(ctx, tx); err != nil {
				return err
			}
			if err := step.Verify(ctx, tx); err != nil {
				return err
			}
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	for _, model := range append(database.AgentRoutingModels(), &ai.ModelBinding{}) {
		require.False(t, m.HasTable(model))
	}
	require.False(t, m.HasColumn(&ai.MediaTask{}, "ProviderLatencyMS"))
	require.False(t, m.HasColumn(&agent.AgentCapabilityApproval{}, "TaskDigest"))
	exec("CREATE INDEX idx_ai_media_trial ON public.ai_media_tasks (env)")
	stale, err := r.Apply(ctx, plan.PlanHash, time.Second)
	require.NoError(t, err)
	require.Equal(t, "UPGRADE_PLAN_CHANGED", stale.ErrorCode)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := step.Apply(ctx, tx); err != nil {
			return err
		}
		return step.Verify(ctx, tx)
	})
	require.ErrorContains(t, err, "idx_ai_media_trial")
	require.False(t, m.HasTable(&ai.ModelBinding{}))
	exec("DROP INDEX public.idx_ai_media_trial")
	exec("INSERT INTO public.ai_media_tasks(tenant_uuid,subject,capability,idempotency_key,request_digest,env,model_key,status,phase,revision,trace_id,request,cancel_status) VALUES (gen_random_uuid(),'test','test','test','test','dev','test','test','test',1,'test','{}','test')")
	changed, err := r.Plan(ctx, "plan")
	require.NoError(t, err)
	require.Equal(t, "UPGRADE_NATIVE_BASELINE_CHANGED", changed.ErrorCode)
	exec("DELETE FROM public.ai_media_tasks WHERE subject='test'")
	plan, err = r.Plan(ctx, "plan")
	require.NoError(t, err)
	require.Empty(t, plan.Blockers)
	result, err := r.Apply(ctx, plan.PlanHash, time.Second)
	require.NoError(t, err)
	require.Equal(t, "succeeded", result.Status, "%+v", result)
	require.NoError(t, step.Verify(ctx, db))
	again, err := r.Plan(ctx, "plan")
	require.NoError(t, err)
	require.Equal(t, "up_to_date", again.Status)
	require.Empty(t, again.Pending)
	exec("DROP INDEX public.idx_ai_media_trial")
	changed, err = r.Plan(ctx, "plan")
	require.NoError(t, err)
	require.Equal(t, "UPGRADE_NATIVE_SCHEMA_DRIFT", changed.ErrorCode)
}

func TestNativeBackendBuildBindsManifestToSourceAndBinary(t *testing.T) {
	root := t.TempDir()
	binary := filepath.Join(root, "backend", "powerx")
	require.NoError(t, os.Mkdir(filepath.Dir(binary), 0700))
	require.NoError(t, os.WriteFile(binary, []byte("isolated binary"), 0700))
	_, err := nativeBackendBuild(root, nativeDevBaseline)
	require.Error(t, err)
	manifest, err := productinfo.GenerateBackend(binary, "core-test", nativeDevBaseline, "", runtime.GOOS, runtime.GOARCH)
	require.NoError(t, err)
	raw, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(binary+".build.json", raw, 0600))
	build, err := nativeBackendBuild(root, nativeDevBaseline)
	require.NoError(t, err)
	require.Equal(t, manifest.BuildID, build)
	_, err = nativeBackendBuild(root, "076ccfa7c75b2d359b84e330d49c6b2c5d443de7")
	require.Error(t, err)
	require.NoError(t, os.WriteFile(binary, []byte("replaced binary"), 0700))
	_, err = nativeBackendBuild(root, nativeDevBaseline)
	require.Error(t, err)
}
