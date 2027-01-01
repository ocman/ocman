package provider

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor/providertest"
)

// A turn a replaced supervisor never dispatched goes to its successor once,
// whether it was refused or the supervisor had already stopped.
func TestTurnMovesToTheSuccessorOfAReplacedSupervisor(t *testing.T) {
	serve := func(turns *atomic.Int32, refusal string) (*Adapter, *http.Server) {
		socket := filepath.Join(providertest.Directory(t), "s")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/hello":
				_ = json.NewEncoder(w).Encode(providerprotocol.Hello{PlatformID: "fake", ProtocolVersion: providerprotocol.CurrentVersion, CLIVersion: "test"})
			case refusal != "":
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(providerprotocol.Error{Code: refusal, Message: "draining"})
			default:
				turns.Add(1)
				_, _ = w.Write([]byte(`{}`))
			}
		})}
		go func() { _ = server.Serve(listener) }()
		t.Cleanup(func() { _ = server.Close() })
		a, err := New(t.Context(), socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)
		return a, server
	}
	for _, tt := range []struct {
		name, refusal, method, path string
		stopped                     bool
		want                        int32
	}{
		{"refused for replacement", providerprotocol.CodeSupervisorReplaced, "POST", "/sessions/s/send", false, 1},
		{"already stopped", "", "POST", "/sessions/s/send", true, 1},
		{"busy", "other", "POST", "/sessions/s/send", false, 0},
		{"abort", "", "POST", "/sessions/s/abort", true, 0},
		{"acknowledgment", "", "POST", "/sessions/s/ack", true, 0},
		{"read", "", "GET", "/sessions", true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var turns atomic.Int32
			next, _ := serve(&turns, "")
			old, server := serve(new(atomic.Int32), tt.refusal)
			old.SetSuccessor(func(context.Context) (*Adapter, error) { return next, nil })
			if tt.stopped {
				_ = server.Close()
				old.client.CloseIdleConnections()
			}
			err := old.call(t.Context(), true, tt.method, tt.path, nil, nil)
			if turns.Load() != tt.want || (err == nil) != (tt.want == 1) {
				t.Fatal(turns.Load(), err)
			}
		})
	}
}
