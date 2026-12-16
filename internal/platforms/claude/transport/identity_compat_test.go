package claudecode

import (
	"strings"
	"testing"
)

// Native work is advertised by a hello capability, not the supervisor
// identity: supervisors started by the previous release keep reattaching and
// only their native work inventory fails closed.
func TestSupervisorIdentityIgnoresNativeWork(t *testing.T) {
	e := newRecoveryEnv(t)
	p, stop := e.start(t, "")
	defer stop()
	if id := p.projects.mgr.Runtime.Identity(); strings.Contains(id, "native-work") {
		t.Fatalf("identity %q retires compatible supervisors", id)
	}
}
