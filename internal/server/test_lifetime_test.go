package server

import (
	"context"
	"testing"
)

// Handler tests do not call Start, but handlers still admit queue jobs,
// idle-edge subscribers and shared project scans. Give them the same lifetime
// and join-before-database-close ordering as a running server.
func ownTestServer(t testing.TB, srv *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	srv.lifetimeCtx = ctx
	if err := srv.queueModule().Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := srv.sharingModule().Start(ctx); err != nil {
		t.Fatal(err)
	}
	srv.pluginsModule().Bind(ctx) // Bind only; discovery must remain explicit.
	t.Cleanup(func() {
		cancel()
		srv.stopPluginProcesses()
		srv.queueModule().Run(ctx)
		srv.sharingModule().Run(ctx)
		srv.pluginsModule().Run(ctx)
		srv.projects.checks.Wait()
		srv.projects.mu.RLock()
		done, running := srv.projects.done, srv.projects.running
		srv.projects.mu.RUnlock()
		if running {
			<-done
		}
	})
}
