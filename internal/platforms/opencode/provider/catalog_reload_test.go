package opencode

import (
	"context"
	"testing"
	"time"
)

func TestCatalogReloadFencesInflightFetch(t *testing.T) {
	cache := newHTTPCache(time.Minute)
	started, release, oldDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release); <-oldDone })
	go func() {
		defer close(oldDone)
		cache.getOrFetch("port", "/agent", func() ([]byte, bool) {
			close(started)
			<-release
			return []byte("old"), true
		})
	}()
	<-started
	cache.invalidatePort("port")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	body, ok := cache.getOrFetchContext(ctx, "port", "/agent", func() ([]byte, bool) {
		return []byte("fresh"), true
	})
	if !ok || string(body) != "fresh" {
		t.Fatalf("post-reload fetch = %q, %v; want fresh without waiting for old fetch", body, ok)
	}
}
