package codexprovider

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
)

func TestNamedCodexChecksNativeLayersForNonGitWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name, layers string
		want         int
	}{
		{"unrelated ancestor", `[{"name":{"type":"user"}}]`, http.StatusOK},
		{"project layer", `[{"name":{"type":"project"},"disabledReason":"not trusted"}]`, http.StatusInternalServerError},
		{"missing layers", `null`, http.StatusInternalServerError},
		{"unknown layer", `[{"name":{"type":"unknown"}}]`, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "review", "workspace")
			for _, path := range []string{dir, filepath.Join(root, ".codex")} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, ".codex", "config.toml"), []byte(`model_provider="other"`), 0o600); err != nil {
				t.Fatal(err)
			}
			physical, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("FAKE_CODEX", "1")
			t.Setenv("FAKE_CODEX_ACP_STATE", filepath.Join(t.TempDir(), "state.json"))
			h := newHarness(t, func(s *codextest.Server) {
				s.Handle("config/read", func(raw json.RawMessage) (any, error) {
					var params struct {
						Cwd           string
						IncludeLayers bool
					}
					if err := json.Unmarshal(raw, &params); err != nil || params.Cwd != physical || !params.IncludeLayers {
						t.Errorf("unexpected config/read request: %s", raw)
					}
					return json.RawMessage(`{"layers":` + tc.layers + `}`), nil
				})
			}, Options{ConnectionAccount: true, Home: codextest.Info.CodexHome, CLI: exe, ACPCommand: acpexec.Command{Executable: exe}})
			var response platforms.CreateSessionResponse
			if got := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: dir}, &response); got != tc.want {
				t.Fatalf("configured Codex create status = %d, want %d", got, tc.want)
			}
			if tc.want == http.StatusOK && response.ID != "thr" {
				t.Fatalf("ACP did not create the session: %+v", response)
			}
		})
	}
}

func TestNamedCodexRejectsProjectConfigBeforeACPLaunch(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte(`model_provider="other"`), 0o600); err != nil {
		t.Fatal(err)
	}
	marker, cli := filepath.Join(dir, "launched"), filepath.Join(dir, "fake-acp")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := &backend{ctx: t.Context(), opts: Options{ConnectionAccount: true, ACPCommand: acpexec.Command{Executable: cli}}}
	a := newACPExecution(b)
	_, err := a.create(t.Context(), platforms.CreateSessionRequest{Directory: dir})
	if err == nil || !strings.Contains(err.Error(), "project configuration") {
		t.Fatalf("project config not rejected: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("ACP launched before named project policy check")
	}
}

func TestNamedCodexProjectPolicyRechecksAncestors(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := newACPExecution(&backend{opts: Options{ConnectionAccount: true}})
	if err := a.checkConnectionProject(t.Context(), filepath.Join(project, "nested")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(project, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".codex", "config.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.checkConnectionProject(t.Context(), filepath.Join(project, "nested")); err == nil {
		t.Fatal("new project config was not detected")
	}
	a.b.opts.ConnectionAccount = false
	if err := a.checkConnectionProject(t.Context(), project); err != nil {
		t.Fatal("legacy project config refused")
	}
}
