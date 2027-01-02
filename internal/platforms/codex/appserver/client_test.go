package codexappserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
	"github.com/ocman/ocman/internal/testutil"
)

// TestMain doubles as a fake `codex` executable: Start runs this test binary
// with FAKE_CODEX set, which serves the fake over stdio.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_CODEX") {
	case "":
		os.Exit(m.Run())
	case "serve":
		if len(os.Args) < 2 || os.Args[1] != "app-server" {
			os.Exit(2)
		}
		// Install handlers before Serve can read the parent's requests.
		s := codextest.Serve(os.Stdin, os.Stdout, func(s *codextest.Server) {
			s.Handle(codexappserver.MethodModelList, func(json.RawMessage) (any, error) {
				return map[string]any{"data": []map[string]any{{"id": "m", "model": "gpt-test", "isDefault": true}}}, nil
			})
		})
		<-s.Done()
		os.Exit(0)
	case "fail":
		os.Exit(3)
	case "hang":
		// Read and ignore everything, then outlive stdin EOF without answering.
		_, _ = io.Copy(io.Discard, os.Stdin)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func attach(t *testing.T, opts codexappserver.Options) (*codexappserver.Client, *codextest.Server) {
	t.Helper()
	s, pipes := codextest.New(t)
	c, err := codexappserver.Attach(ctx(t), pipes.Reader, pipes.Writer, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, s
}

func params[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHandshake(t *testing.T) {
	c, s := attach(t, codexappserver.Options{ExperimentalAPI: true, OptOut: []string{"item/plan/delta"},
		Client: codexappserver.ClientInfo{Name: "ocman", Version: "1.2.3"}})
	if c.Info != codextest.Info {
		t.Fatalf("Info = %+v", c.Info)
	}
	calls := s.Calls()
	init := params[codexappserver.InitializeParams](t, calls[0].Params)
	if calls[0].Method != "initialize" || init.ClientInfo.Version != "1.2.3" || !init.Capabilities.ExperimentalAPI ||
		!slices.Equal(init.Capabilities.OptOutNotificationMethods, []string{"item/plan/delta"}) {
		t.Fatalf("initialize = %s", calls[0].Params)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(s.Notifications(), "initialized") {
		if time.Now().After(deadline) {
			t.Fatal("initialized was not sent")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHandshakeFailure(t *testing.T) {
	s, pipes := codextest.New(t)
	s.Handle("initialize", func(json.RawMessage) (any, error) {
		return nil, &codexappserver.RPCError{Code: -32600, Message: "nope"}
	})
	_, err := codexappserver.Attach(ctx(t), pipes.Reader, pipes.Writer, codexappserver.Options{})
	if err == nil || !strings.Contains(err.Error(), "initialize") {
		t.Fatalf("err = %v", err)
	}
}

func TestListThreadsPages(t *testing.T) {
	c, s := attach(t, codexappserver.Options{})
	s.Handle("thread/list", func(raw json.RawMessage) (any, error) {
		p := params[codexappserver.ThreadListParams](t, raw)
		switch p.Cursor {
		case "":
			return map[string]any{"data": []any{map[string]any{"id": "a", "source": map[string]any{"subAgent": map[string]any{}}}}, "nextCursor": "c1"}, nil
		case "c1":
			return map[string]any{"data": []any{map[string]any{"id": "b", "source": "cli"}}, "nextCursor": nil}, nil
		}
		return nil, errors.New("bad cursor")
	})
	archived := true
	threads, err := c.ListThreads(ctx(t), codexappserver.ThreadListParams{Cursor: "ignored", Archived: &archived, SourceKinds: codexappserver.AllSourceKinds})
	if err != nil || len(threads) != 2 || threads[0].Source.Kind != "subAgent" || threads[1].ID != "b" {
		t.Fatalf("ListThreads = %+v, %v", threads, err)
	}
	if got := string(s.Calls()[1].Params); !strings.Contains(got, `"archived":true`) || !strings.Contains(got, `"subAgentThreadSpawn"`) || !strings.Contains(got, `"limit":100`) {
		t.Fatalf("first page params = %s", got)
	}
	page, next, err := c.ListThreadsPage(ctx(t), codexappserver.ThreadListParams{})
	if err != nil || next != "c1" || len(page) != 1 || page[0].ID != "a" {
		t.Fatalf("first page = %+v %q %v", page, next, err)
	}
	page, next, err = c.ListThreadsPage(ctx(t), codexappserver.ThreadListParams{Cursor: "c1"})
	if err != nil || next != "" || len(page) != 1 || page[0].ID != "b" {
		t.Fatalf("last page = %+v %q %v", page, next, err)
	}
	if _, _, err = c.ListThreadsPage(ctx(t), codexappserver.ThreadListParams{Cursor: "bad"}); err == nil {
		t.Fatal("page error hidden")
	}
}

func TestListThreadsRepeatedCursorAndError(t *testing.T) {
	c, s := attach(t, codexappserver.Options{})
	s.Handle("thread/list", func(json.RawMessage) (any, error) {
		return map[string]any{"data": []any{}, "nextCursor": "same"}, nil
	})
	if _, err := c.ListThreads(ctx(t), codexappserver.ThreadListParams{}); err == nil || !strings.Contains(err.Error(), "repeated cursor") {
		t.Fatalf("err = %v", err)
	}
	s.Handle("thread/list", func(json.RawMessage) (any, error) { return nil, errors.New("db") })
	if _, err := c.ListThreads(ctx(t), codexappserver.ThreadListParams{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestStartProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts := codexappserver.Options{CLI: exe, Env: testutil.IsolatedEnv("FAKE_CODEX=serve")}
	c, err := codexappserver.Start(ctx(t), opts)
	if err != nil {
		t.Fatal(err)
	}
	models, err := c.ListModels(ctx(t), false)
	if err != nil || len(models) != 1 || models[0].Model != "gpt-test" {
		t.Fatalf("ListModels = %+v, %v", models, err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
}

func TestStartProcessFailures(t *testing.T) {
	if _, err := codexappserver.Start(ctx(t), codexappserver.Options{CLI: "/nonexistent/codex"}); err == nil || !strings.Contains(err.Error(), "starting codex app-server") {
		t.Fatalf("missing binary err = %v", err)
	}
	exe, _ := os.Executable()
	// The child exits before answering initialize.
	_, err := codexappserver.Start(ctx(t), codexappserver.Options{CLI: exe, Env: testutil.IsolatedEnv("FAKE_CODEX=fail")})
	if err == nil || !errors.Is(err, codexappserver.ErrClosed) {
		t.Fatalf("early exit err = %v", err)
	}
}

// A child that never answers initialize and ignores stdin EOF is killed and
// reaped once the handshake deadline passes.
func TestStartUnresponsiveChild(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := codexappserver.Start(hctx, codexappserver.Options{CLI: exe, Env: testutil.IsolatedEnv("FAKE_CODEX=hang")})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after its handshake deadline")
	}
}
