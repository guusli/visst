package railsjobs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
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

// Rails.cache entries as ActiveSupport::Cache::Coder writes them with the
// 7.1 cache format (load_defaults 8.1): a two-byte signature, the value's
// type, expires_at as a little-endian double (-1.0 for none), the version's
// length as a little-endian int32 (-1 for none), then the value. A String
// value is stored as its bytes, its type naming the encoding.
const (
	cacheSignature0 = 0x00
	cacheSignature1 = 0x11
	cacheUTF8       = 0x02
	cacheBinary     = 0x03
	cacheASCII      = 0x04
	cacheHeaderSize = 2 + 1 + 8 + 4
)

// WriteCacheIfAbsent is Rails.cache.write(key, value, expires_in:,
// unless_exist: true) of a US-ASCII String (SecureRandom.uuid): SET NX PX
// with the entry Rails would write. It reports whether the key was set.
func (c *Client) WriteCacheIfAbsent(ctx context.Context, key, value string, expiresIn time.Duration) (bool, error) {
	entry := encodeCacheString(value, c.now().Add(expiresIn))
	set, err := c.redis.SetNX(ctx, key, entry, expiresIn).Result()
	if err != nil {
		return false, fmt.Errorf("railsjobs: write cache %s: %w", key, err)
	}
	return set, nil
}

// ReadCacheString is Rails.cache.read(key) of an entry holding a String:
// ok is false when the key is missing, expired, or holds anything else.
func (c *Client) ReadCacheString(ctx context.Context, key string) (string, bool, error) {
	raw, err := c.redis.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("railsjobs: read cache %s: %w", key, err)
	}
	value, ok := decodeCacheString(raw, c.now())
	return value, ok, nil
}

func encodeCacheString(value string, expiresAt time.Time) []byte {
	entry := make([]byte, cacheHeaderSize, cacheHeaderSize+len(value))
	entry[0], entry[1], entry[2] = cacheSignature0, cacheSignature1, cacheASCII
	expires := float64(expiresAt.UnixNano()) / 1e9
	binary.LittleEndian.PutUint64(entry[3:11], math.Float64bits(expires))
	binary.LittleEndian.PutUint32(entry[11:15], math.MaxUint32)
	return append(entry, value...)
}

func decodeCacheString(raw []byte, now time.Time) (string, bool) {
	if len(raw) < cacheHeaderSize || raw[0] != cacheSignature0 || raw[1] != cacheSignature1 {
		return "", false
	}
	switch raw[2] {
	case cacheUTF8, cacheBinary, cacheASCII:
	default:
		return "", false
	}
	expires := math.Float64frombits(binary.LittleEndian.Uint64(raw[3:11]))
	if expires >= 0 && float64(now.UnixNano())/1e9 >= expires {
		return "", false
	}
	versionLength := int32(binary.LittleEndian.Uint32(raw[11:15]))
	start := cacheHeaderSize
	if versionLength > 0 {
		start += int(versionLength)
	}
	if start > len(raw) {
		return "", false
	}
	return string(raw[start:]), true
}
