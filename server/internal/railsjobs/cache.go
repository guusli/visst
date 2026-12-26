package railsjobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// DeleteCache removes a Rails.cache entry. Rails' cache is a
// redis_cache_store on the same REDIS_URL as Sidekiq, without a namespace, so
// the entry's key is the Rails cache key as it is.
func (c *Client) DeleteCache(ctx context.Context, key string) error {
	if err := c.redis.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("railsjobs: delete cache %s: %w", key, err)
	}
	return nil
}

// IncrementCache is Rails.cache.increment(key, 1, expires_in:) on the
// redis_cache_store: INCRBY, then an expiry that only a new counter gets
// (EXPIRE NX, or a TTL check before Redis 7, as Rails falls back to). The
// counter is a plain Redis integer, which Rails reads back as it is.
func (c *Client) IncrementCache(ctx context.Context, key string, expiresIn time.Duration) (int64, error) {
	pipe := c.redis.Pipeline()
	count := pipe.IncrBy(ctx, key, 1)
	expire := pipe.ExpireNX(ctx, key, expiresIn)
	_, err := pipe.Exec(ctx)
	if err == nil {
		return count.Val(), nil
	}
	if count.Err() != nil || !strings.Contains(strings.ToLower(expire.Err().Error()), "syntax") {
		return 0, fmt.Errorf("railsjobs: increment cache %s: %w", key, err)
	}
	ttl, err := c.redis.TTL(ctx, key).Result()
	if err != nil {
		return 0, fmt.Errorf("railsjobs: ttl of %s: %w", key, err)
	}
	if ttl < 0 {
		if err := c.redis.Expire(ctx, key, expiresIn).Err(); err != nil {
			return 0, fmt.Errorf("railsjobs: expire %s: %w", key, err)
		}
	}
	return count.Val(), nil
}

// PeekCounter is the count a counter holds, 0 when it is not set.
func (c *Client) PeekCounter(ctx context.Context, key string) (int64, error) {
	count, err := c.redis.Get(ctx, key).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("railsjobs: read counter %s: %w", key, err)
	}
	return count, nil
}
