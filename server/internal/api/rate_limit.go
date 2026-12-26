package api

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// rateLimited is ActionController's rate_limit with Current.user.id as
// `by`: the counter "rate-limit:<scope>:<name>:<by>" in Rails.cache, a
// redis_cache_store on REDIS_URL (the Redis Go enqueues jobs in), counted
// with INCRBY and EXPIRE NX as RedisCacheStore#increment does, so Go and
// Rails share it. Like the store's failsafe, a Redis error lets the
// request through.
func (s *Server) rateLimited(ctx context.Context, key string, limit int64, within time.Duration) bool {
	count, err := s.jobs.IncrementCache(ctx, key, within)
	if err != nil {
		slog.Error("rate limit counter", "key", key, "err", err)
		return false
	}
	return count > limit
}

// railsRateLimitKey is the cache key rate_limit counts in.
func railsRateLimitKey(scope, name, by string) string {
	return strings.Join([]string{"rate-limit", scope, name, by}, ":")
}
