package intercept

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// keptBound is the most names the resolver cache may keep (resolveCacheMax).
// It is written as a literal so this test states the bound it holds the cache
// to instead of restating the constant it is checking.
const keptBound = 2048

func cachedNames(c *resolveCache) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func resolverCalls(r *fakeResolver, host string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[host]
}

// TestResolveCacheDoesNotKeepEveryNameItResolved is the bound: one gate serves
// every task of the process, so a name that is resolved once must not stay in
// the cache for the life of the process.
func TestResolveCacheDoesNotKeepEveryNameItResolved(t *testing.T) {
	res := newFakeResolver()
	c := newResolveCache(res)
	ctx := context.Background()
	names := 4 * keptBound
	for n := 0; n < names; n++ {
		host := fmt.Sprintf("h%d.example", n)
		res.answers[host] = []string{"93.184.216.34"}
		if _, err := c.lookup(ctx, host, false); err != nil {
			t.Fatalf("lookup %d: %v", n, err)
		}
	}
	if got := cachedNames(c); got > keptBound {
		t.Fatalf("the cache kept %d names, more than the %d it may keep", got, keptBound)
	}
}

// TestResolveCacheKeepsTheAnswerItJustResolved: the bound must not cost the
// answer that was just paid for, so the newest name is served without a second
// lookup.
func TestResolveCacheKeepsTheAnswerItJustResolved(t *testing.T) {
	res := newFakeResolver()
	c := newResolveCache(res)
	ctx := context.Background()
	for n := 0; n < 2*keptBound; n++ {
		host := fmt.Sprintf("h%d.example", n)
		res.answers[host] = []string{"93.184.216.34"}
		if _, err := c.lookup(ctx, host, false); err != nil {
			t.Fatalf("lookup %d: %v", n, err)
		}
	}
	newest := fmt.Sprintf("h%d.example", 2*keptBound-1)
	if _, err := c.lookup(ctx, newest, false); err != nil {
		t.Fatalf("lookup %s: %v", newest, err)
	}
	if got := resolverCalls(res, newest); got != 1 {
		t.Fatalf("the resolver was asked for %s %d times, want 1: the cache dropped the answer it had just kept", newest, got)
	}
}

// TestResolveCacheKeepsEveryNameUnderTheBound: the bound only starts to drop
// answers once it is reached.
func TestResolveCacheKeepsEveryNameUnderTheBound(t *testing.T) {
	res := newFakeResolver()
	c := newResolveCache(res)
	ctx := context.Background()
	names := keptBound / 2
	for n := 0; n < names; n++ {
		host := fmt.Sprintf("h%d.example", n)
		res.answers[host] = []string{"93.184.216.34"}
		for round := 0; round < 2; round++ {
			if _, err := c.lookup(ctx, host, false); err != nil {
				t.Fatalf("lookup %s: %v", host, err)
			}
		}
		if got := resolverCalls(res, host); got != 1 {
			t.Fatalf("the resolver was asked for %s %d times, want 1: the cache did not reuse its answer", host, got)
		}
	}
	if got := cachedNames(c); got != names {
		t.Fatalf("the cache kept %d names, want all %d", got, names)
	}
}

// TestResolveCacheDropsAnAnswerPastItsTTL: an expired answer is resolved again,
// and fresh skips an answer that is still live.
func TestResolveCacheDropsAnAnswerPastItsTTL(t *testing.T) {
	res := newFakeResolver()
	res.answers["h.example"] = []string{"93.184.216.34"}
	c := newResolveCache(res)
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx := context.Background()
	for round := 0; round < 2; round++ {
		if _, err := c.lookup(ctx, "h.example", false); err != nil {
			t.Fatalf("lookup: %v", err)
		}
	}
	if got := resolverCalls(res, "h.example"); got != 1 {
		t.Fatalf("the resolver was asked %d times inside the TTL, want 1", got)
	}
	now = now.Add(resolveCacheTTL)
	if _, err := c.lookup(ctx, "h.example", false); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got := resolverCalls(res, "h.example"); got != 2 {
		t.Fatalf("the resolver was asked %d times after the TTL, want 2", got)
	}
	if _, err := c.lookup(ctx, "h.example", true); err != nil {
		t.Fatalf("fresh lookup: %v", err)
	}
	if got := resolverCalls(res, "h.example"); got != 3 {
		t.Fatalf("a fresh lookup used the cache: the resolver was asked %d times, want 3", got)
	}
}

// TestResolveCacheRefreshingAnAnswerKeepsItsRoom: a fresh lookup of a name the
// cache already holds replaces that answer. It needs no room, so it must not
// cost another live name its place.
func TestResolveCacheRefreshingAnAnswerKeepsItsRoom(t *testing.T) {
	res := newFakeResolver()
	c := newResolveCache(res)
	ctx := context.Background()
	for n := 0; n < keptBound; n++ {
		host := fmt.Sprintf("h%d.example", n)
		res.answers[host] = []string{"93.184.216.34"}
		if _, err := c.lookup(ctx, host, false); err != nil {
			t.Fatalf("lookup %s: %v", host, err)
		}
	}
	if got := cachedNames(c); got != keptBound {
		t.Fatalf("the cache kept %d names before the refresh, want %d", got, keptBound)
	}
	if _, err := c.lookup(ctx, "h0.example", true); err != nil {
		t.Fatalf("fresh lookup: %v", err)
	}
	if got := cachedNames(c); got != keptBound {
		t.Fatalf("the cache kept %d names after refreshing one of them, want %d: the refresh cost another name its place", got, keptBound)
	}
	if got := resolverCalls(res, "h0.example"); got != 2 {
		t.Fatalf("the resolver was asked for h0.example %d times, want 2: the fresh lookup did not refresh the answer", got)
	}
}
