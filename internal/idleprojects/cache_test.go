package idleprojects

import (
	"strconv"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func cachedSetup(t *testing.T, count map[string]int) (*Module, *fakePlatform, *inventoryRuntime) {
	t.Helper()
	m, original, runtime := setup(t)
	p := &inventoryPlatform{fakePlatform: original}
	r := &inventoryRuntime{fakeRuntime: runtime, resolutions: count}
	m.deps.Targets = func() []Target { return []Target{{Platform: p, Runtime: r}} }
	return m, original, r
}

func TestProbeCacheSurvivesPasses(t *testing.T) {
	probed := map[string]int{}
	m, p, r := cachedSetup(t, probed)
	now := time.Now()
	sweep(t, m, now)
	sweep(t, m, now.Add(time.Minute)) // Past the timeout; the stop path must re-probe.
	if probed["/repo"] != 2 {
		t.Fatalf("probes = %v, want one cached pass plus one fresh stop probe", probed)
	}
	if r.stops != 1 {
		t.Fatalf("stops = %d, want the cached pass to cull on deadline", r.stops)
	}
	if len(m.probes) != 1 {
		t.Fatalf("probe cache = %v", m.probes)
	}
	if p.lists != 0 {
		t.Fatalf("platform listings = %d, want zero", p.lists)
	}
}

func TestProbeCacheExpires(t *testing.T) {
	probed := map[string]int{}
	m, _, _ := cachedSetup(t, probed)
	sweep(t, m, time.Now())
	if probed["/repo"] != 1 {
		t.Fatalf("probes = %v", probed)
	}
	for key, hit := range m.probes {
		hit.expiresAt = time.Now().Add(-time.Second)
		m.probes[key] = hit
	}
	sweep(t, m, time.Now().Add(time.Minute))
	if probed["/repo"] != 3 { // Expired main-pass probe plus the fresh stop probe.
		t.Fatalf("probes = %v, want an expired entry to re-probe", probed)
	}
}

func TestProbeCacheBoundsSize(t *testing.T) {
	m, _, _ := cachedSetup(t, map[string]int{})
	for i := range maxProbeResults {
		m.rememberProbe(probeKey{platform: "bulk", directory: "/x" + strconv.Itoa(i)}, "/root")
	}
	if len(m.probes) != maxProbeResults {
		t.Fatalf("cache size = %d", len(m.probes))
	}
	m.rememberProbe(probeKey{platform: "bulk", directory: "/one-more"}, "/root")
	if len(m.probes) != 1 { // Live entries were all fresh, so the cache dropped wholesale.
		t.Fatalf("cache did not evict at the bound: %d", len(m.probes))
	}
}

func TestMissingDirectoriesAreNeverCached(t *testing.T) {
	probed := map[string]int{}
	m, p, r := cachedSetup(t, probed)
	p.sessions = append(p.sessions, db.Session{ID: "gone", Directory: "/deleted/checkout", Status: db.StatusDone})
	r.missing = map[string]bool{"/deleted/checkout": true}
	now := time.Now()
	sweep(t, m, now)
	sweep(t, m, now.Add(time.Second))
	if probed["/deleted/checkout"] != 2 {
		t.Fatalf("missing-directory probes = %v, want one per pass", probed)
	}
	for key := range m.probes {
		if key.directory == "/deleted/checkout" {
			t.Fatal("a missing directory was cached")
		}
	}
}

func TestPlatformWithoutProjectionIsUncertain(t *testing.T) {
	m, _, r := setup(t)
	m.deps.Targets = func() []Target { return []Target{{Platform: &unprojectedPlatform{}, Runtime: r}} }
	candidates, err := m.sweep(t.Context(), time.Now())
	if err != nil || !candidates {
		t.Fatalf("candidates=%v err=%v, want an uncertain pass", candidates, err)
	}
	if r.stops != 0 {
		t.Fatal("culled without a projection")
	}
}

type unprojectedPlatform struct{ platforms.Platform }

func (unprojectedPlatform) ID() platforms.ID { return "unprojected" }
