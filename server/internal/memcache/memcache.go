// Package memcache holds values for a while, in memory: one process serves
// the app and runs its jobs, and nothing kept here matters after a restart.
package memcache

import (
	"sync"
	"time"
)

type Cache struct {
	mu      sync.Mutex
	entries map[string]entry
	now     func() time.Time
}

type entry struct {
	value string
	ends  time.Time
}

func New() *Cache {
	return &Cache{entries: map[string]entry{}, now: time.Now}
}

// SetIfAbsent stores the value unless the key holds one, and says whether it
// did.
func (c *Cache) SetIfAbsent(key, value string, ttl time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for held, e := range c.entries {
		if !now.Before(e.ends) {
			delete(c.entries, held)
		}
	}
	if _, held := c.entries[key]; held {
		return false
	}
	c.entries[key] = entry{value: value, ends: now.Add(ttl)}
	return true
}

// DeleteIf removes the key when it still holds the value.
func (c *Cache) DeleteIf(key, value string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[key].value == value {
		delete(c.entries, key)
	}
}
