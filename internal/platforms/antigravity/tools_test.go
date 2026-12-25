package antigravity

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/state"
)

func TestSamePortRestartWaitsForMCP(t *testing.T) {
	installRuntimeTools(t)
	root := t.TempDir()
	db, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := Config{Root: filepath.Join(root, "standalone"), DataDir: root, State: db, WaitForMCP: true}
	const addr = "127.0.0.1:42"
	first, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	first.SetMCPAddr(addr)
	first.runtime.slot.Wait()
	endpoint, requests := registerEventSupervisor(t, first)
	first.Close()

	restarted, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	select {
	case path := <-requests:
		t.Fatalf("startup contacted supervisor before MCP publication: %s", path)
	case <-time.After(200 * time.Millisecond):
	}
	restarted.SetMCPAddr(addr)
	restarted.runtime.slot.Wait()
	adapter, got, draining, _ := restarted.runtime.slot.State()
	if adapter == nil || got != endpoint || draining {
		t.Fatalf("expected reattachment to %s, got %q draining=%t", endpoint, got, draining)
	}
	if len(requests) == 0 {
		t.Fatal("startup did not probe surviving supervisor")
	}
	for len(requests) > 0 {
		if path := <-requests; path != "/hello" {
			t.Fatalf("unexpected recovery request: %s", path)
		}
	}
}

func TestPrivateSkills(t *testing.T) {
	root := t.TempDir()
	db, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := Config{Root: filepath.Join(root, "standalone", "agy"), State: db, DataDir: root, Skills: map[string][]byte{"ocman-sessions": []byte("session instructions")}}
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	config := filepath.Join(root, "antigravity", "native", "config")
	data, err := os.ReadFile(filepath.Join(config, "skills", "ocman-sessions", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(data), "session instructions") {
		t.Fatalf("private skill: %q, %v", data, err)
	}
	if err := os.Rename(config, config+"-old"); err != nil {
		t.Fatal(err)
	}
	standalone := t.TempDir()
	if err := os.Symlink(standalone, config); err != nil {
		t.Fatal(err)
	}
	p, err = NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatalf("optional skills disabled Antigravity: %v", err)
	}
	p.Close()
	if _, err := os.Stat(filepath.Join(standalone, "skills")); !os.IsNotExist(err) {
		t.Fatal("modified standalone configuration")
	}
}

func TestManagedTools(t *testing.T) {
	p, _ := newTestPlatform(t)
	sink, ok := any(p).(interface{ SetMCPAddr(string) })
	if !ok {
		t.Fatal("managed platform cannot receive the bound MCP listener")
	}
	rt := p.runtime.manager.Runtime
	before := rt.Identity()
	// The setting reaches the supervisor without an MCP listener.
	if args := rt.Args(); !slices.Contains(args, "--prompt-suggestions-file") || slices.Contains(args, "--mcp-addr") {
		t.Fatalf("launch without MCP: %q", args)
	}
	sink.SetMCPAddr("127.0.0.1:42")
	args := strings.Join(rt.Args(), " ")
	if before == rt.Identity() || !strings.Contains(args, "--prompt-suggestions-file "+promptsuggest.Path(filepath.Dir(p.runtime.stateDir))+" --mcp-addr 127.0.0.1:42 --mcp-token-file "+mcpauth.TokenPath(filepath.Dir(p.runtime.stateDir))) {
		t.Fatalf("unexpected launch: %s", args)
	}
}
