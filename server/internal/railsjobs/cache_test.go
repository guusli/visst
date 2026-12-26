package railsjobs

import (
	"context"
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
