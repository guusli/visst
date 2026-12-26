package railsjobs

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestIncrementCacheKeepsTheFirstExpiry(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { rdb.Close() })
	client := NewWithRedis(rdb)
	ctx := context.Background()
	key := "rate-limit:api/v1/me:user"
	for want := int64(1); want <= 3; want++ {
		count, err := client.IncrementCache(ctx, key, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("count %d, want %d", count, want)
		}
		server.FastForward(10 * time.Second)
	}
	if ttl := server.TTL(key); ttl != 30*time.Second {
		t.Errorf("ttl %s: a later increment moved the expiry", ttl)
	}
	server.Set("plain", "4")
	if count, err := client.IncrementCache(ctx, "plain", time.Minute); err != nil || count != 5 {
		t.Fatalf("existing counter: %d, %v", count, err)
	}
	if ttl := server.TTL("plain"); ttl != time.Minute {
		t.Errorf("a counter without expiry gets one: ttl %s", ttl)
	}
}

// An entry Rails 8.1 wrote with Rails.cache.write(key, SecureRandom.uuid,
// expires_in: 5.minutes, unless_exist: true).
var railsLockEntry = []byte{0, 17, 4, 215, 115, 48, 169, 9, 204, 218, 65, 255, 255, 255, 255,
	55, 100, 101, 97, 53, 48, 51, 98, 45, 49, 56, 52, 54, 45, 52, 49, 55, 99, 45, 56, 48, 101, 50, 45, 51, 51, 55, 101, 97, 55, 49, 102, 57, 100, 55, 48}

func TestCacheEntryAsRailsWritesIt(t *testing.T) {
	expires := math.Float64frombits(binary.LittleEndian.Uint64(railsLockEntry[3:11]))
	expiresAt := time.Unix(0, int64(expires*1e9))
	value, ok := decodeCacheString(railsLockEntry, expiresAt.Add(-time.Second))
	if !ok || value != "7dea503b-1846-417c-80e2-337ea71f9d70" {
		t.Fatalf("decoded %q %v", value, ok)
	}
	if _, ok := decodeCacheString(railsLockEntry, expiresAt.Add(time.Second)); ok {
		t.Fatal("an expired entry must read as missing")
	}
	encoded := encodeCacheString(value, expiresAt)
	if !bytes.Equal(encoded[:3], railsLockEntry[:3]) || !bytes.Equal(encoded[11:], railsLockEntry[11:]) {
		t.Fatalf("encoded % x, want % x", encoded, railsLockEntry)
	}
	if math.Abs(math.Float64frombits(binary.LittleEndian.Uint64(encoded[3:11]))-expires) > 1e-6 {
		t.Fatal("expires_at differs")
	}
}

// RAILS_CACHE_PROBE_REDIS_URL writes an entry for Rails to read back:
// Rails.cache.read("railsjobs:cache-probe").
func TestWriteCacheForRails(t *testing.T) {
	url := os.Getenv("RAILS_CACHE_PROBE_REDIS_URL")
	if url == "" {
		t.Skip("RAILS_CACHE_PROBE_REDIS_URL not set")
	}
	client, err := New(url)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteCache(context.Background(), "railsjobs:cache-probe"); err != nil {
		t.Fatal(err)
	}
	set, err := client.WriteCacheIfAbsent(context.Background(), "railsjobs:cache-probe", "0b0e5c1e-0000-4000-8000-000000000001", time.Minute)
	if err != nil || !set {
		t.Fatalf("write: %v %v", set, err)
	}
}
