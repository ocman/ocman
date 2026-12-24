package remote

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func asideOwner(t *testing.T, handler AsidesHandler) (*remotePlatform, *RemoteConn) {
	t.Helper()
	reg := platforms.NewRegistry()
	reg.Register(policyTestPlatform{&fakePlatform{id: "opencode", sessions: []db.Session{{ID: testSessionID}}}})
	owner := NewServer(reg, nil, "owner", "test")
	if handler != nil {
		owner.UseAsides(handler)
	}
	enableOwnerSessions(t, owner.registry)
	ln, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "token", TrustedOverlay: true}, owner)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(ln.Stop)
	conn := NewRemoteConn("grpc://"+ln.Addr(), "token")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return newRemotePlatform(conn, "opencode", func() string { return "owner" }), conn
}

func TestRemoteAsidesRoundTrip(t *testing.T) {
	want := asides.Request{Operation: asides.Ask, Root: testSessionID, Binding: testSessionID, Question: "why?", Snapshot: asides.Snapshot{History: "h", Model: "m", Directory: "/d"}}
	adapter, conn := asideOwner(t, func(_ context.Context, platform string, req asides.Request) (asides.Result, error) {
		if platform != "opencode" || !reflect.DeepEqual(req, want) {
			t.Errorf("owner got %s %+v", platform, req)
		}
		return asides.Result{Number: 2, Refused: &asides.Refusal{Status: 409, Message: "busy"}}, nil
	})
	got, err := adapter.Asides(t.Context(), want)
	if err != nil || got.Number != 2 || got.Refused == nil || got.Refused.Status != 409 {
		t.Fatalf("result = %+v %v", got, err)
	}
	conn.Close()
	if _, err := adapter.Asides(t.Context(), want); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("offline = %v", err)
	}
}

func TestRemoteAsidesOldOwnerIsUnsupported(t *testing.T) {
	adapter, _ := asideOwner(t, nil)
	if _, err := adapter.Asides(t.Context(), asides.Request{}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("old owner = %v", err)
	}
}

func TestRemoteAsidesValidation(t *testing.T) {
	reg := platforms.NewRegistry()
	reg.Register(policyTestPlatform{&fakePlatform{id: "opencode", sessions: []db.Session{{ID: testSessionID}}}})
	reg.Register(&fakePlatform{id: "r-other:opencode"})
	srv := NewServer(reg, nil, "owner", "test").UseAsides(func(context.Context, string, asides.Request) (asides.Result, error) {
		t.Error("invalid request reached the handler")
		return asides.Result{}, nil
	})
	valid, _ := json.Marshal(asides.Request{Root: testSessionID, Binding: testSessionID})
	missing, _ := json.Marshal(asides.Request{Root: "x", Binding: "missing"})
	large, _ := json.Marshal(asides.Request{Root: testSessionID, Binding: testSessionID, Question: string(make([]byte, maxAsideRequest))})
	for _, tc := range []struct {
		platform string
		payload  []byte
		want     codes.Code
	}{
		{"opencode", []byte("bad"), codes.InvalidArgument},
		{"opencode", []byte(`{}`), codes.InvalidArgument},
		{"opencode", large, codes.InvalidArgument},
		{"opencode", missing, codes.NotFound},
		{"unknown", valid, codes.NotFound},
		{"r-other:opencode", valid, codes.InvalidArgument},
	} {
		if _, err := srv.Asides(t.Context(), &pb.CallReq{Platform: tc.platform, Payload: tc.payload}); status.Code(err) != tc.want {
			t.Errorf("%s %.20s = %v", tc.platform, tc.payload, err)
		}
	}
	enableOwnerSessions(t, reg)
	if _, err := srv.Asides(t.Context(), &pb.CallReq{Platform: "opencode", Payload: missing}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("native reference = %v", err)
	}
}
