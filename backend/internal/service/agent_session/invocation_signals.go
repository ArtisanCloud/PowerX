package agent_session

import (
	"context"
	"sync"
	"time"

	m "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/agent"
	repo "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/repository/agent"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// These invalidations only wake the legacy in-process executor and its SSE
// subscribers. Durable (031) runs use their existing ordered Redis stream.
// A signal contains no state or permission. Every reader checks SQL again.
type invocationSignals struct {
	client    *redis.Client
	namespace string
	mu        sync.Mutex
	watchers  map[string]map[chan struct{}]struct{}
}

// ConfigureInvocationSignals shares the existing Event Fabric connection
// between replicas. Standalone services without Redis use local wakeups.
func (s *Service) ConfigureInvocationSignals(client *redis.Client, namespace string) {
	s.signals.client, s.signals.namespace = client, namespace
}

func (b *invocationSignals) channel(tenant, session, run uuid.UUID) string {
	return b.namespace + ":agent:session:changed:" + tenant.String() + ":" + session.String() + ":" + run.String()
}

type invocationWatch struct {
	local  <-chan struct{}
	remote <-chan interface{}
	close  func()
}

func (b *invocationSignals) subscribe(ctx context.Context, tenant, session, run uuid.UUID) (invocationWatch, error) {
	name := b.channel(tenant, session, run)
	if b.client != nil {
		sub := b.client.Subscribe(ctx, name)
		if _, err := sub.ReceiveTimeout(ctx, 3*time.Second); err != nil {
			_ = sub.Close()
			return invocationWatch{}, ErrDependency
		}
		// Reconnection itself also requires a fresh read. The state may have
		// changed during the gap.
		return invocationWatch{remote: sub.ChannelWithSubscriptions(), close: func() { _ = sub.Close() }}, nil
	}
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.watchers == nil {
		b.watchers = map[string]map[chan struct{}]struct{}{}
	}
	if b.watchers[name] == nil {
		b.watchers[name] = map[chan struct{}]struct{}{}
	}
	b.watchers[name][ch] = struct{}{}
	return invocationWatch{local: ch, close: func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.watchers[name], ch)
		if len(b.watchers[name]) == 0 {
			delete(b.watchers, name)
		}
	}}, nil
}

func (b *invocationSignals) notify(ctx context.Context, tenant, session, run uuid.UUID) error {
	name := b.channel(tenant, session, run)
	if b.client != nil {
		return b.client.Publish(ctx, name, "changed").Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.watchers[name] {
		select {
		case ch <- struct{}{}:
		default: // A wakeup is already pending.
		}
	}
	return nil
}

// WaitInvocation does one read after subscribing, then waits for changes or
// the original deadline. Keep the access check separate from status reads.
func (s *Service) WaitInvocation(ctx context.Context, session, id uuid.UUID) (Invocation, error) {
	owner, err := s.owner(ctx, SessionCapability)
	if err != nil {
		return Invocation{}, err
	}
	if session == uuid.Nil || id == uuid.Nil || s.durableRuns != nil {
		return Invocation{}, ErrInvalid
	}
	watch, err := s.signals.subscribe(ctx, owner.TenantUUID, session, id)
	if err != nil {
		return Invocation{}, err
	}
	defer watch.close()
	current, err := s.GetInvocation(ctx, session, id)
	if err != nil || (current.Status != "running" && current.Status != "cancelling") {
		return current, err
	}
	timeout := time.NewTimer(current.DeadlineAt.Sub(s.now()))
	defer timeout.Stop()
	auth := time.NewTicker(30 * time.Second)
	defer auth.Stop()
	for {
		select {
		case <-ctx.Done():
			return Invocation{}, ctx.Err()
		case <-auth.C:
			if err := s.CheckAccess(ctx); err != nil {
				return Invocation{}, err
			}
			continue
		case <-timeout.C:
		case <-watch.local:
		case _, ok := <-watch.remote:
			if !ok {
				return Invocation{}, ErrDependency
			}
		}
		return s.GetInvocation(ctx, session, id)
	}
}

// Register before checking the cancellation flag to cover a cancel that
// wins the race with executor startup. Join the listener before finalization.
func (s *Service) watchCancellation(ctx context.Context, owner repo.SessionOwner, run *m.ServiceInvocation, cancel context.CancelFunc) (func(), error) {
	watch, err := s.signals.subscribe(ctx, owner.TenantUUID, run.SessionUUID, run.UUID)
	if err != nil {
		return nil, err
	}
	active := func() bool {
		row, err := s.repo.Invocation(ctx, owner, run.SessionUUID, run.UUID)
		return err == nil && row.CancelRequestedAt == nil && row.Status == "running"
	}
	if !active() {
		watch.close()
		return nil, ErrDependency
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer watch.close()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-watch.local:
			case _, ok := <-watch.remote:
				if !ok {
					cancel()
					return
				}
			}
			if !active() {
				cancel()
				return
			}
		}
	}()
	return func() { close(stop); <-done }, nil
}
