package agent_session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	capmodel "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	setting "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/setting"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestInvocationSignalsNoPollingAndReplay(t *testing.T) {
	for _, mode := range []string{"local", "replica", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			svc, db, ctx, agent := fixture(t)
			ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			tenant := uuid.MustParse(reqctx.GetTenantUUID(ctx))
			require.NoError(t, db.Create(&capmodel.CapabilityRecord{CapabilityID: InvokeCapability, PluginID: "core", PluginVersion: "1", Title: "test", CapabilitiesHash: "hash", ProtocolHash: "hash", Status: "published"}).Error)
			require.NoError(t, db.Create(&capmodel.CapabilityRegistration{TenantUUID: tenant.String(), CapabilityID: InvokeCapability, Status: "published", ContractRef: "test", Version: 1}).Error)
			require.NoError(t, db.Model(&setting.PluginInstanceConfig{}).Where("plugin_id = ?", "plugin.test").Update("value_json", datatypes.JSON([]byte(`{"client_id":"plugin.test","allowed_capabilities":["com.corex.agent.session.manage","com.corex.agent.invoke"]}`))).Error)
			listener := svc
			if mode != "local" {
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				t.Cleanup(func() { _ = client.Close() })
				listener = NewService(db)
				svc.ConfigureInvocationSignals(client, "test")
				listener.ConfigureInvocationSignals(client, "test")
			}
			executor := &controlledExecutor{started: make(chan struct{}), release: make(chan struct{})}
			svc.executor = executor
			session, err := svc.Create(ctx, agent, "")
			require.NoError(t, err)
			message, err := svc.Append(ctx, session.SessionUUID, "message", "user", "test")
			require.NoError(t, err)
			var reads atomic.Int32
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("observe_session_reads", func(query *gorm.DB) {
				if _, ok := query.Statement.Dest.(*m.ServiceInvocation); ok {
					reads.Add(1)
				}
			}))
			run, err := svc.Invoke(ctx, session.SessionUUID, message.MessageUUID, "run")
			require.NoError(t, err)
			select {
			case <-executor.started:
			case <-ctx.Done():
				t.Fatal("executor did not start")
			}
			wait := func(ctx context.Context) (Invocation, error) {
				return listener.WaitInvocation(ctx, session.SessionUUID, run.InvocationUUID)
			}
			other := *reqctx.GetClaims(ctx)
			other.PluginID, other.Subject = "plugin.other", "client:plugin.other"
			_, err = wait(reqctx.WithClaims(ctx, &other))
			require.ErrorIs(t, err, ErrNotFound)
			wake := make(chan Invocation, 1)
			errs := make(chan error, 1)
			before := reads.Load()
			go func() {
				for {
					current, e := wait(ctx)
					if e != nil {
						errs <- e
						return
					}
					if current.Status == "running" || current.Status == "cancelling" {
						continue
					}
					wake <- current
					return
				}
			}()
			require.Eventually(t, func() bool { return reads.Load() > before }, time.Second, 5*time.Millisecond)
			quiet := reads.Load()
			select {
			case <-time.After(350 * time.Millisecond):
			case e := <-errs:
				t.Fatal(e)
			case <-wake:
				t.Fatal("unexpected completion")
			}
			require.Equal(t, quiet, reads.Load(), "a quiet invocation should not poll SQL for cancellation or status")
			require.NoError(t, listener.signals.notify(ctx, uuid.New(), session.SessionUUID, run.InvocationUUID))
			want := "succeeded"
			if mode == "cancel" {
				want = "cancelled"
				_, err = listener.Cancel(ctx, session.SessionUUID, run.InvocationUUID)
				require.NoError(t, err)
			} else {
				close(executor.release)
			}
			select {
			case current := <-wake:
				require.Equal(t, want, current.Status)
			case e := <-errs:
				t.Fatal(e)
			case <-ctx.Done():
				t.Fatal("no terminal signal")
			}
			replay, err := wait(ctx)
			require.NoError(t, err)
			require.Equal(t, want, replay.Status)
			require.Equal(t, run.InvocationUUID, replay.InvocationUUID)
			svc.signals.mu.Lock()
			count := len(svc.signals.watchers)
			svc.signals.mu.Unlock()
			require.Zero(t, count)
			messages, _, err := listener.Messages(ctx, session.SessionUUID, 1, 10)
			require.NoError(t, err)
			if mode == "cancel" {
				require.Len(t, messages, 1)
			} else {
				require.Len(t, messages, 2)
			}
		})
	}
}
