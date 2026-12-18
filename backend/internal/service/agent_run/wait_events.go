package agent_run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// WaitForEvents only observes a stream, it never claims or acknowledges work.
// XREAD uses the last delivered ID so a change between Read and Wait cannot
// be lost. Limit each block to release the pooled connection and recheck
// cancellation and live authorization even during a quiet run.
func (s *RedisStore) WaitForEvents(ctx context.Context, identity Snapshot, cursor uint64) (bool, error) {
	if s == nil || s.client == nil || !validScope(identity) {
		return false, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, key := s.runKeys(identity)
	events, err := s.client.XRead(ctx, &redis.XReadArgs{
		Streams: []string{key, fmt.Sprintf("%d-0", cursor)}, Count: 1, Block: 2 * time.Second,
	}).Result()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(events) > 0 && len(events[0].Messages) > 0, nil
}
