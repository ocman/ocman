package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func TestParseModels(t *testing.T) {
	for out, want := range map[string]string{
		`{"models":[{"model_id":"auto","model_name":"Auto"},{"model_name":"claude-sonnet"}],"default_model":"auto"}`: "auto=Auto,claude-sonnet=claude-sonnet",
		`[{"modelId":"a","modelName":"A"},{"id":"b","name":"B"},{"id":"b"}]`:                                         "a=A,b=B",
		`{"models":[{"id":"bad\u001b[31m"},{"id":"good"}]}`:                                                          "good=good",
		`{"models":[]}`:             "",
		`{"models":[{"slug":"x"}]}`: "error",
		`Available models:`:         "error",
	} {
		models, err := parseModels([]byte(out))
		var got []string
		for _, m := range models {
			if m.Provider != ID || m.ProviderName != "Kiro" || !m.IsAvailable {
				t.Errorf("model = %+v", m)
			}
			got = append(got, m.Model+"="+m.ModelName)
		}
		if err != nil {
			got = []string{"error"}
		}
		if strings.Join(got, ",") != want {
			t.Errorf("parse %q = %q, want %q", out, got, want)
		}
	}
}

func TestCatalogIsCachedUntilAConnectionCheck(t *testing.T) {
	newStore(t)
	p, dir := fakeKiro(t, testConfig(t)), t.TempDir()
	calls := filepath.Join(dir, "calls")
	p.CLI = filepath.Join(dir, cliName)
	script := func(body string) {
		testutil.WriteScript(t, p.CLI, "#!/bin/sh\necho \"$KIRO_HOME $*\" >> '"+calls+"'\n"+body)
	}
	list := func() (*platforms.DirectoryCatalog, error) {
		return p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
	}
	script("echo 'Not logged in.' >&2\nexit 1\n") // as Kiro 3.14.0
	if _, err := list(); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("failing list = %v", err)
	}
	script("echo nonsense\n")
	if _, err := list(); err == nil || !strings.Contains(err.Error(), "unexpected output") {
		t.Fatalf("unknown output = %v", err)
	}
	script("echo '{\"models\":[{\"model_id\":\"auto\"}]}'\n")
	for range 2 {
		if got, err := list(); err != nil || len(got.Models.Models) != 1 || !got.LiveConnection {
			t.Fatalf("list = %+v, %v", got, err)
		}
	}
	lines := func() []string {
		data, err := os.ReadFile(calls)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	home, _ := p.HistoryIdentity(t.Context())
	if got := lines(); len(got) != 3 || got[2] != home.SourceKey+" chat --list-models --format json" {
		t.Fatalf("calls = %q", got)
	}
	p.RefreshModelCatalog()
	if _, err := list(); err != nil || len(lines()) != 4 {
		t.Fatalf("connection check kept the old list: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.catalog.sem <- struct{}{}
	defer func() { <-p.catalog.sem }()
	if _, err := p.catalog.DirectoryCatalog(ctx, p.CLI); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled list = %v", err)
	}
}

func TestResolveModelNeverNeedsTheList(t *testing.T) {
	c := agent().Catalog
	for ref, want := range map[string]string{"": "", "kiro/auto": "auto", "claude-sonnet": "claude-sonnet"} {
		if got, err := c.ResolveModel(t.Context(), "/missing", ref, ""); err != nil || got != want {
			t.Errorf("resolve %q = %q, %v", ref, got, err)
		}
	}
	if _, err := c.ResolveModel(t.Context(), "/missing", "auto", "high"); !errors.Is(err, platforms.ErrUnsupported) {
		t.Errorf("reasoning level = %v, want unsupported", err)
	}
}

func TestFailureNamesTheReasonWithoutQuotingThePrompt(t *testing.T) {
	rpc := func(data string) error {
		return fmt.Errorf("prompt: %w", &acp.RequestError{Code: -32000, Message: "secret prompt", Data: json.RawMessage(data)})
	}
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"This session is open in another Kiro program. Close it there and send your message again.", rpc(`{"errorType":"SessionHeldElsewhereError"}`)},
		{"Kiro is not signed in. Run kiro-cli login on the machine running Ocman.", rpc(`{"errorType":"SignInRequiredError"}`)},
		{"Kiro could not finish this turn (ThrottlingError).", rpc(`{"errorType":"ThrottlingError"}`)},
		{"Kiro could not finish this turn (error -32000).", rpc(`{"errorType":"secret prompt"}`)},
		{"Kiro could not finish this turn (error -32000).", rpc(`"secret prompt"`)},
		{"Kiro could not finish this turn.", errors.New("secret prompt")},
	} {
		if got := failure(tc.err); got != tc.want {
			t.Errorf("failure = %q, want %q", got, tc.want)
		}
	}
}
