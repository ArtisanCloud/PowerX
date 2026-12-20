package mediaevents

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mediasvc "github.com/ArtisanCloud/PowerX/internal/service/media"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestStreamReauthorizationWindow(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	expiry := now.Add(55 * time.Second)
	claims := &reqctx.CoreXClaims{RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(expiry)}}
	ctx := reqctx.WithClaims(context.Background(), claims)
	seconds := make(map[int]bool)
	for range 78 {
		d := reauthorizeAt(ctx, now, time.Minute)
		require.False(t, d.After(expiry))
		require.False(t, d.Before(now.Add(48*time.Second)))
		seconds[int(d.Sub(now)/time.Second)] = true
	}
	require.Greater(t, len(seconds), 1)
	require.Equal(t, expiry, reauthorizeAt(ctx, now.Add(50*time.Second), time.Minute))
	require.Equal(t, expiry, reauthorizeAt(ctx, now.Add(time.Minute), time.Minute))
	require.Equal(t, now.Add(time.Second), reauthorizeAt(ctx, now, time.Second))
}

type statusRecorder struct {
	*httptest.ResponseRecorder
	once  sync.Once
	ready chan<- struct{}
}

func (r *statusRecorder) Flush() {
	r.ResponseRecorder.Flush()
	r.once.Do(func() { r.ready <- struct{}{} })
}

func TestConcurrentStreamsShareReadBudgetWithoutHoldingItWhileIdle(t *testing.T) {
	const streams = 78
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	asset := uuid.NewString()
	ready := make(chan struct{}, streams)
	var active, checks, reads atomic.Int32
	full := make(chan struct{})
	hold := make(chan struct{})
	var once sync.Once
	check := func(ctx context.Context) error {
		checks.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		if n > 8 {
			t.Errorf("concurrent checks: %d", n)
		}
		if n == 8 {
			once.Do(func() { close(full) })
		}
		select {
		case <-hold:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	status := func(ctx context.Context) (*mediasvc.ImageDerivatives, error) {
		reads.Add(1)
		return &mediasvc.ImageDerivatives{AssetUUID: asset, Status: "queued"}, nil
	}
	engine := gin.New()
	engine.GET("/events", func(c *gin.Context) {
		serve(c, client, "tenant", asset, check, status, time.Minute, time.Minute)
	})
	for range streams {
		wg.Go(func() {
			w := &statusRecorder{ResponseRecorder: httptest.NewRecorder(), ready: ready}
			engine.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "event: status") {
				t.Errorf("initial snapshot missing, status=%d", w.Code)
			}
		})
	}
	select {
	case <-full:
	case <-ctx.Done():
		t.Fatal("read budget never filled")
	}
	waiting, stop := context.WithCancel(ctx)
	stop()
	require.Error(t, withStreamRead(waiting, func() error {
		t.Fatal("cancelled request performed a database read")
		return nil
	}))
	close(hold)
	for range streams {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("idle subscribers prevented other streams from opening")
		}
	}
	require.EqualValues(t, 3*streams, checks.Load())
	require.EqualValues(t, streams, reads.Load())
	require.Empty(t, streamReads)
	cancel()
	wg.Wait()
	channel := mediasvc.ImageDerivativeEventChannel("tenant", asset)
	require.Eventually(t, func() bool {
		counts, err := client.PubSubNumSub(context.Background(), channel).Result()
		return err == nil && counts[channel] == 0
	}, time.Second, 10*time.Millisecond)
}

func TestHeartbeatsNeverReadStatusAndConnectionReauthorizes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	var reads atomic.Int32
	engine := gin.New()
	asset := uuid.NewString()
	engine.GET("/events", func(c *gin.Context) {
		serve(c, client, "tenant", asset, nil, func(context.Context) (*mediasvc.ImageDerivatives, error) {
			reads.Add(1)
			return &mediasvc.ImageDerivatives{AssetUUID: asset, Status: "queued"}, nil
		}, time.Second, 10*time.Millisecond)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest("GET", "/events", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), ": keepalive")
	require.Contains(t, w.Body.String(), "event: reconnect")
	require.Equal(t, int32(1), reads.Load(), "idle heartbeats cannot become status polling")
}

func TestExpiredCredentialCannotOpenOrEmitStatus(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	var reads atomic.Int32
	engine := gin.New()
	engine.GET("/events", func(c *gin.Context) {
		claims := &reqctx.CoreXClaims{RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Second))}}
		c.Request = c.Request.WithContext(reqctx.WithClaims(c.Request.Context(), claims))
		serve(c, client, "tenant", uuid.NewString(), nil, func(context.Context) (*mediasvc.ImageDerivatives, error) { reads.Add(1); return nil, nil }, time.Minute, time.Second)
	})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest("GET", "/events", nil))
	require.Equal(t, 401, w.Code)
	require.Zero(t, reads.Load())
	require.NotContains(t, w.Body.String(), "event: status")
}

func TestCancelledClientReleasesRedisSubscription(t *testing.T) {
	mini := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	asset := uuid.NewString()
	channel := mediasvc.ImageDerivativeEventChannel("tenant", asset)
	engine := gin.New()
	closed := make(chan struct{})
	engine.GET("/events", func(c *gin.Context) {
		defer close(closed)
		serve(c, client, "tenant", asset, nil, func(context.Context) (*mediasvc.ImageDerivatives, error) {
			return &mediasvc.ImageDerivatives{Status: "queued"}, nil
		}, time.Minute, time.Second)
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/events", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(r)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode)
	cancel()
	_ = resp.Body.Close()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("subscription handler did not exit")
	}
	require.Eventually(t, func() bool {
		counts, err := client.PubSubNumSub(context.Background(), channel).Result()
		return err == nil && counts[channel] == 0
	}, time.Second, 10*time.Millisecond)
}
