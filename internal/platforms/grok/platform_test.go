package grok

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// TestGrokAgentProcess replays the shapes recorded from Grok 2.0.31. It is a
// disposable stdio peer, never a real installed agent.
func TestGrokAgentProcess(t *testing.T) {
	if os.Getenv("OCMAN_GROK_TEST_PROCESS") != "1" {
		return
	}
	mode, signedIn := os.Args[len(os.Args)-1], false
	out := bufio.NewWriter(os.Stdout)
	raw := func(line string) { _, _ = out.WriteString(line + "\n"); _ = out.Flush() }
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				MethodID  string `json:"methodId"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			os.Exit(1)
		}
		reply := func(result string) { raw(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + result + `}`) }
		fail := func(e string) { raw(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"error":` + e + `}`) }
		update := func(u, meta string) {
			raw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + m.Params.SessionID + `","update":` + u + `,"_meta":` + meta + `}}`)
		}
		switch m.Method {
		case "initialize":
			auth := map[string]string{"signed-in": `{"id":"cached_token","name":"Cached"},`, "api-key": `{"id":"xai.api_key","name":"Key"},`}[mode]
			reply(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"list":{},"resume":{},"close":{}}},"authMethods":[` + auth + `{"id":"grok.com","name":"Grok Build"}]}`)
		case "authenticate":
			signedIn = m.Params.MethodID != "grok.com"
			reply(`{}`)
		case "session/list":
			reply(`{"sessions":[{"sessionId":"held","cwd":"/work","title":"Open elsewhere","updatedAt":"2026-12-30T22:40:00Z"},{"sessionId":"done","cwd":"/work","title":"Echo","updatedAt":"2026-12-30T22:34:00Z"}]}`)
		case "session/load":
			if !signedIn {
				fail(`{"code":-32000,"message":"Authentication required"}`)
				continue
			}
			if m.Params.SessionID == "held" {
				fail(`{"code":-32600,"message":"Invalid request","data":{"code":"held_by_other_process","heldBy":"other_window"}}`)
				continue
			}
			update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"first"},"_meta":{"messageId":"prompt-1"}}`, `{"agentTimestampMs":1000}`)
			update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"second"},"_meta":{"messageId":"prompt-2"}}`, `{"agentTimestampMs":2000}`)
			update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}`, `{"agentTimestampMs":3000}`)
			update(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Execute","kind":"execute","status":"completed","rawInput":{"command":"echo hi"},"content":[{"type":"content","content":{"type":"text","text":"hi"}}]}`, `{"agentTimestampMs":3500}`)
			update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}`, `{"agentTimestampMs":4000}`)
			reply(`{}`)
		default:
			reply(`{}`)
		}
	}
	os.Exit(0)
}

func fakeGrok(t *testing.T, mode string) *Platform {
	t.Helper()
	p, err := newPlatform(t.TempDir(), os.Args[0], acpexec.Options{
		Command: acpexec.Command{Executable: os.Args[0], Args: []string{"-test.run=TestGrokAgentProcess", "--", mode}},
		Env:     append(os.Environ(), "OCMAN_GROK_TEST_PROCESS=1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestImportsHistoryWithNativeMessageBoundariesAndTimes(t *testing.T) {
	for _, mode := range []string{"signed-in", "api-key"} {
		t.Run(mode, func(t *testing.T) {
			p := fakeGrok(t, mode)
			entries, err := p.HistoryInventory(t.Context())
			if err != nil || len(entries) != 2 {
				t.Fatalf("inventory = %+v, %v", entries, err)
			}
			snapshot, err := p.HistorySnapshot(t.Context(), "done")
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshot.Messages) != 3 {
				t.Fatalf("consecutive prompts were merged: %d messages", len(snapshot.Messages))
			}
			for i, want := range []db.TimeInfo{{Created: 1000}, {Created: 2000}, {Created: 3000, Completed: 4000}} {
				var data db.MessageData
				if err := json.Unmarshal(snapshot.Messages[i].Data, &data); err != nil || *data.Time != want {
					t.Fatalf("message %d time = %+v, %v; want %+v", i, data.Time, err, want)
				}
			}
			if snapshot.Session.TimeCreated != 1000 || snapshot.Session.Title != "Echo" || snapshot.Session.Platform != ID {
				t.Fatalf("session = %+v", snapshot.Session)
			}
		})
	}
}

func TestSessionOpenInAnotherGrokIsDeferredWithoutRestartingTheReader(t *testing.T) {
	p := fakeGrok(t, "signed-in")
	if _, err := p.HistorySnapshot(t.Context(), "held"); !errors.Is(err, db.ErrHistoryChanged) || errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("held session = %v, want a deferred read", err)
	}
	if _, err := p.HistorySnapshot(t.Context(), "done"); err != nil {
		t.Fatalf("a held session blocked another one: %v", err)
	}
}

func TestSignedOutGrokReportsHowToSignIn(t *testing.T) {
	_, err := fakeGrok(t, "signed-out").HistoryInventory(t.Context())
	if !errors.Is(err, platforms.ErrHistoryUnavailable) || !strings.Contains(err.Error(), "grok login") {
		t.Fatalf("signed out = %v", err)
	}
}

func TestUsesTheGrokHomeOfTheCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", "")
	if got := DefaultHome(); got != filepath.Join(home, ".grok") {
		t.Fatalf("default home = %q", got)
	}
	t.Setenv("GROK_HOME", "/elsewhere")
	if got := DefaultHome(); got != "/elsewhere" {
		t.Fatalf("GROK_HOME ignored: %q", got)
	}
	if _, err := New("relative", ""); err == nil {
		t.Fatal("accepted a relative home")
	}
	t.Setenv("PATH", t.TempDir())
	p, err := New(home, "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if id, err := p.HistoryIdentity(t.Context()); err != nil || id.SourceKey != home || p.Available(t.Context()) {
		t.Fatalf("identity = %+v, %v", id, err)
	}
}

func TestSessionsAreReadOnly(t *testing.T) {
	p, ctx := fakeGrok(t, "signed-in"), t.Context()
	if p.ID() != ID || p.DisplayName() != "Grok" || !p.Available(ctx) || p.Capabilities().Composer {
		t.Fatal("unexpected platform description")
	}
	if life, err := p.SessionLifecycle(ctx, "done"); err != nil || !life.ReadOnly || life.Status != db.StatusDone {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if access, err := p.SessionAccess(ctx, "done"); err != nil || access != platforms.SessionReadOnly {
		t.Fatalf("access = %v, %v", access, err)
	}
	sessions, err := p.Sessions(ctx, "", 0)
	permissions, permissionsErr := p.ListPermissions(ctx, "done")
	questions, questionsErr := p.ListQuestions(ctx, "done")
	if len(sessions)+len(permissions)+len(questions) != 0 || errors.Join(err, permissionsErr, questionsErr) != nil || p.LiveStatus("done") != nil {
		t.Fatal("reported runtime state for history")
	}
	_, createErr := p.CreateSession(ctx, platforms.CreateSessionRequest{})
	if !errors.Is(createErr, platforms.ErrCreationRejected) {
		t.Fatalf("create = %v, want a definite rejection", createErr)
	}
	_, forkErr := p.ForkSession(ctx, platforms.ForkSessionRequest{})
	_, rulesErr := p.PermissionRules(ctx, "done")
	for name, err := range map[string]error{
		"create": createErr, "fork": forkErr, "rules": rulesErr,
		"send":      p.SendMessage(ctx, platforms.SendMessageRequest{}),
		"command":   p.ExecuteCommand(ctx, platforms.ExecuteCommandRequest{}),
		"shell":     p.RunShell(ctx, platforms.RunShellRequest{}),
		"abort":     p.Abort(ctx, platforms.AbortRequest{}),
		"rename":    p.RenameSession(ctx, platforms.RenameSessionRequest{}),
		"set rules": p.SetPermissionRules(ctx, platforms.SetPermissionRulesRequest{}),
		"compact":   p.Compact(ctx, platforms.CompactRequest{}),
		"move":      p.MoveSession(ctx, platforms.MoveSessionRequest{}),
		"events":    p.ProxyEvents(ctx, "done", nil, nil),
	} {
		if !errors.Is(err, platforms.ErrUnsupported) {
			t.Errorf("%s = %v, want unsupported", name, err)
		}
	}
	for name, err := range map[string]error{
		"permission": p.RespondPermission(ctx, platforms.RespondPermissionRequest{}),
		"question":   p.RespondQuestion(ctx, platforms.RespondQuestionRequest{}),
		"reject":     p.RejectQuestion(ctx, platforms.RejectQuestionRequest{}),
	} {
		if !errors.Is(err, platforms.ErrNotFound) {
			t.Errorf("%s = %v, want not found", name, err)
		}
	}
}

func TestInspectionReportsTheInstalledCLI(t *testing.T) {
	previous := runVersion
	t.Cleanup(func() { runVersion = previous })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !strings.Contains(got.Prerequisites[0].Detail, "not found") {
		t.Fatalf("missing CLI = %+v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "grok"), []byte("#!/bin/sh\necho 'grok 9.9.9 (test)'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := InspectConfiguration(t.Context()); err != nil || !got.Ready || got.NativeVersion != "9.9.9" {
		t.Fatalf("installed CLI = %+v, %v", got, err)
	}
	p, err := New(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	runVersion = func(context.Context, string) ([]byte, error) { return []byte("cursor 1.0"), nil }
	if got, err := p.InspectConnection(t.Context()); err != nil || got.Ready {
		t.Fatalf("another program named grok = %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.InspectConnection(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspection = %v", err)
	}
}
