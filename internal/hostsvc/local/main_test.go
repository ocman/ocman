package local

import (
	"os"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// TestMain isolates the host (see testutil.IsolateHost) so machineRoot(),
// which every OpenCode ensure creates, never touches the developer's home
// and no runtime reaches the user's tmux servers.
func TestMain(m *testing.M) {
	isolated := testutil.IsolateHost()
	// Scripted timeouts are permanent; keep their retries short.
	runningProbeBudget = 50 * time.Millisecond
	code := m.Run()
	isolated()
	os.Exit(code)
}
