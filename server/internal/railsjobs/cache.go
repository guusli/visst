package railsjobs

import (
	"context"
	"fmt"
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
