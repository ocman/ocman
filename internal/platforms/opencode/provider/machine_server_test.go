package opencode

import (
	"context"
	"net/http"
	"testing"

	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

// withMachineServer publishes port as the v2 machine server for one test.
func withMachineServer(t *testing.T, port string) {
	t.Helper()
	td.SetMachineServer(port)
	t.Cleanup(func() { td.SetMachineServer("") })
}

// A session in a directory no instance was discovered for resolves to the
// machine server end to end (resolvePort → NativeQueued).
func TestResolvePort_UnknownDirectoryUsesMachineServer(t *testing.T) {
	const sid, dir = "sess-machine-port", "/tmp/proj-machine-port"
	f := newV2Fake(t, true, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/session/"+sid {
			writeJSONBody(w, `{"data":{"id":"sess-machine-port","location":{"directory":"/tmp/proj-machine-port"}}}`)
			return true
		}
		if r.URL.Path == "/api/session/"+sid+"/inbox" {
			writeJSONBody(w, `{"data":[{"id":"msg_1","type":"user","delivery":"queue","payload":{"text":"x"}}]}`)
			return true
		}
		return false
	})
	withTestPort(t, "/somewhere/else", "1")
	withMachineServer(t, f.Port())
	a := New(newTestDBWithSession(t, sid, dir), nil, nil, ocapi.Auth{})
	msgs, err := a.NativeQueued(context.Background(), sid)
	if err != nil || len(msgs) != 1 || msgs[0].ID != "msg_1" {
		t.Fatalf("NativeQueued via machine port = %+v, %v", msgs, err)
	}
}
