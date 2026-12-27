package memcache

import (
	"testing"
	"time"
)

func TestSetIfAbsentHoldsUntilItEnds(t *testing.T) {
	now := time.Now()
	cache := New()
	cache.now = func() time.Time { return now }
	if !cache.SetIfAbsent("key", "first", time.Minute) {
		t.Fatal("a free key was not set")
	}
	if cache.SetIfAbsent("key", "second", time.Minute) {
		t.Error("a held key was set again")
	}
	cache.DeleteIf("key", "second")
	if cache.SetIfAbsent("key", "second", time.Minute) {
		t.Error("another holder's value was deleted")
	}
	now = now.Add(time.Minute)
	if !cache.SetIfAbsent("key", "second", time.Minute) {
		t.Error("the key was still held after it ended")
	}
	cache.DeleteIf("key", "second")
	if !cache.SetIfAbsent("key", "third", time.Minute) {
		t.Error("the holder could not delete its value")
	}
}
