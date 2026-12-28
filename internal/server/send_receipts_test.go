package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func lostReply() error {
	return fmt.Errorf("%w: %w", platforms.ErrPlatformUnreachable, &url.Error{Op: "Post", URL: "http://x", Err: errors.New("connection reset")})
}

func sendReceiptServer(t *testing.T, send func(platforms.SendMessageRequest) error) (*Server, *int) {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{
		PlatformID: "fake", SessionList: []db.Session{mkSession("fake", "s1", "t", 1)}, SendMessageFn: send,
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: "done", Directory: "/home/u/proj"}}, nil
		},
	})
	launches := 0
	srv.hostRouter = hostsvc.NewRouter(&ensureHost{ensure: func(context.Context, hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
		launches++
		return &hostsvc.EnsureRuntimeResult{Launched: true}, nil
	}})
	return srv, &launches
}

func postKeyed(srv *Server, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/session/s1/message?platform=fake", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	rr := httptest.NewRecorder()
	mux := http.NewServeMux()
	srv.mountSessionRoutes(mux)
	mux.ServeHTTP(rr, req)
	return rr
}

// The agent may be working on a prompt whose reply was lost, so nothing may
// send it again without the user.
func TestUnconfirmedSendIsNotReplayed(t *testing.T) {
	sends := 0
	srv, launches := sendReceiptServer(t, func(platforms.SendMessageRequest) error { sends++; return lostReply() })
	for range 2 {
		rr := postKeyed(srv, "k1", `{"message":"go"}`)
		// The composer replays a 5xx by itself, never a 422.
		if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "could not be confirmed") {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	}
	if sends != 1 || *launches != 0 {
		t.Fatalf("sent %d times after %d relaunches, want once and none", sends, *launches)
	}
	if queuedSendReason(platforms.CheckDelivery(lostReply())) == "" {
		t.Fatal("the queue does not say why the message stopped")
	}
}

func TestSendRefusedBeforeDeliveryStillRelaunches(t *testing.T) {
	sends := 0
	srv, launches := sendReceiptServer(t, func(platforms.SendMessageRequest) error {
		if sends++; sends == 1 {
			return fmt.Errorf("%w: %w", platforms.ErrPlatformUnreachable, &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}})
		}
		return nil
	})
	if rr := postKeyed(srv, "k1", `{"message":"go"}`); rr.Code != http.StatusNoContent || sends != 2 || *launches != 1 {
		t.Fatalf("got %d after %d sends and %d relaunches", rr.Code, sends, *launches)
	}
}

func TestRepeatedSendIDIsDeliveredOnce(t *testing.T) {
	sends := 0
	entered, release := make(chan struct{}), make(chan struct{})
	srv, _ := sendReceiptServer(t, func(req platforms.SendMessageRequest) error {
		sends++
		if req.Message == "slow" {
			close(entered)
			<-release
		}
		if req.Message == "bad model" && sends == 2 {
			return &platforms.UpstreamError{Status: 400, Message: "no such model"}
		}
		return nil
	})
	// The browser lost the first request and repeated it while it still ran.
	codes := make(chan int, 2)
	go func() { codes <- postKeyed(srv, "k1", `{"message":"slow"}`).Code }()
	<-entered
	go func() { codes <- postKeyed(srv, "k1", `{"message":"slow"}`).Code }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if a, b := <-codes, <-codes; a != http.StatusNoContent || b != http.StatusNoContent || sends != 1 {
		t.Fatalf("codes %d and %d after %d sends", a, b, sends)
	}
	// A definite refusal delivered nothing, so the same ID may try again.
	if rr := postKeyed(srv, "k2", `{"message":"bad model"}`); rr.Code != http.StatusUnprocessableEntity {
		t.Fatal(rr.Code)
	}
	if rr := postKeyed(srv, "k2", `{"message":"bad model"}`); rr.Code != http.StatusNoContent || sends != 3 {
		t.Fatalf("retry = %d after %d sends", rr.Code, sends)
	}
	// Without an ID, equal messages are separate messages.
	for range 2 {
		if rr := postMessage(t, srv, "s1", `{"message":"again"}`); rr.Code != http.StatusNoContent {
			t.Fatal(rr.Code)
		}
	}
	if sends != 5 {
		t.Fatalf("%d sends, want 5", sends)
	}
}

func TestSendReceiptsExpireAndHonorCancellation(t *testing.T) {
	var r sendReceipts
	now := time.Unix(1000, 0)
	first, _ := r.claim(t.Context(), "k", now)
	if first == nil {
		t.Fatal("first claim refused")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if again, _ := r.claim(ctx, "k", now); again != nil || ctx.Err() == nil {
		t.Fatal("a cancelled repeat claimed a running send")
	}
	first(http.StatusNoContent, "")
	if again, prior := r.claim(t.Context(), "k", now); again != nil || prior.status != http.StatusNoContent {
		t.Fatal("a delivered send was claimed again")
	}
	if again, _ := r.claim(t.Context(), "k", now.Add(sendReceiptTTL+time.Second)); again == nil {
		t.Fatal("receipt never expires")
	}
}

// On the mounted route the running send holds the conversation lock. Its repeat
// must wait for that answer; a 409 would make the user send it again.
func TestRepeatedSendWaitsBehindTheConversationLock(t *testing.T) {
	srv, native, id := canonicalPlatformFixture(t)
	native.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: "done", Directory: "/repo"}}, nil
	}
	sends := 0
	entered, release := make(chan struct{}), make(chan struct{})
	native.SendMessageFn = func(platforms.SendMessageRequest) error {
		sends++
		close(entered)
		<-release
		return nil
	}
	mux := http.NewServeMux()
	srv.mountSessionRoutes(mux)
	codes := make(chan int, 2)
	send := func() {
		req := httptest.NewRequest(http.MethodPost, "/api/session/"+id+"/message?platform=test", strings.NewReader(`{"message":"go"}`))
		req.Header.Set("Idempotency-Key", "k1")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		codes <- rr.Code
	}
	go send()
	select {
	case <-entered:
	case code := <-codes:
		t.Fatalf("send ended with %d before it reached the platform", code)
	}
	go send()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if a, b := <-codes, <-codes; a != http.StatusNoContent || b != http.StatusNoContent || sends != 1 {
		t.Fatalf("codes %d and %d after %d sends", a, b, sends)
	}
}
