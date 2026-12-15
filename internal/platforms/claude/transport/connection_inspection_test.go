package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeDefaultAccountUsesNativeLogin(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "/different-inherited-account")
	dir := filepath.Join(home, ".claude")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(home, ".claude.json"):      `{"customApiKeyResponses":{},"mcpNeedsAuthNoticed":{},"oauthAccount":{}}`,
		filepath.Join(dir, "policy-limits.json"): `{"restrictions":{"allow_remote_control":{"allowed":true}},"defaults":{"remote_control_at_startup":false},"monitoring_notice":null,"compliance_taints":[]}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cli := filepath.Join(home, "claude")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
if [ "${CLAUDE_CONFIG_DIR+set}" = set ]; then exit 1; fi
case "$*" in
  --version) echo '2.1.278 (Claude Code)';;
  '--setting-sources user auth status --json') printf '{"loggedIn":true,"configDirectory":"%s/.claude","authMethod":"claude.ai","email":"work@example.invalid"}' "$HOME";;
  *) exit 1;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := &claudePlatform{cli: cli, configDir: dir, connectionAccount: true, defaultLogin: true}
	got, err := p.InspectConnection(t.Context())
	if err != nil || !got.Ready {
		t.Fatalf("default login rejected: %+v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy-limits.json"), []byte(`{"restrictions":{"apiKeyHelper":{"allowed":true}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if inspectSettings(dir, true) {
		t.Fatal("unexpected policy accepted")
	}
}

func TestClaudeNativeConnectionInspection(t *testing.T) {
	for _, tc := range []struct {
		name, version, method, email string
		logged, ready, supported     bool
		exit                         string
	}{
		{"subscription", "2.1.278 (Claude Code)", "claude.ai", "person@example.invalid", true, true, true, "0"},
		{"logged-out", "2.1.268 (Claude Code)", "none", "", false, false, true, "1"},
		{"old", "2.1.220 (Claude Code)", "claude.ai", "person@example.invalid", true, false, false, "0"},
		{"unknown-version", "3.0.0 (Claude Code)", "claude.ai", "person@example.invalid", true, false, false, "0"},
		{"helper", "2.1.278 (Claude Code)", "api_key_helper", "person@example.invalid", true, false, false, "0"},
		{"cloud", "2.1.278 (Claude Code)", "third_party", "person@example.invalid", true, false, false, "0"},
		{"wrong-directory", "2.1.278 (Claude Code)", "claude.ai", "person@example.invalid", true, false, false, "0"},
		{"no-label", "2.1.278 (Claude Code)", "claude.ai", "", true, false, false, "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "calls")
			if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			cli := filepath.Join(dir, "claude")
			reported := config
			if tc.name == "wrong-directory" {
				reported = "/other-account"
			}
			data, _ := json.Marshal(map[string]any{"loggedIn": tc.logged, "authMethod": tc.method, "email": tc.email, "configDirectory": reported})
			if err := os.WriteFile(filepath.Join(dir, "status"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nprintf '%s|%s|%s|%s\\n' \"$*\" \"$CLAUDE_CONFIG_DIR\" \"${ANTHROPIC_API_KEY-unset}\" \"${CLAUDE_CODE_USE_BEDROCK-unset}\" >> \"$INSPECT_LOG\"\ncase \"$*\" in --version) echo \"$INSPECT_VERSION\";; '--setting-sources user auth status --json') cat \"$INSPECT_STATUS\"; exit \"$INSPECT_EXIT\";; *) exit 98;; esac\n"
			if err := os.WriteFile(cli, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("INSPECT_LOG", log)
			t.Setenv("INSPECT_STATUS", filepath.Join(dir, "status"))
			t.Setenv("INSPECT_VERSION", tc.version)
			t.Setenv("INSPECT_EXIT", tc.exit)
			t.Setenv("ANTHROPIC_API_KEY", "owner-secret")
			t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")
			t.Setenv("CLAUDE_CONFIG_DIR", "/owner")
			p := &claudePlatform{cli: cli, configDir: config, connectionAccount: true}
			got, err := p.InspectConnection(t.Context())
			if tc.name == "subscription" {
				t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
				got, err = InspectConfiguration(t.Context(), config)
			}
			if err != nil || got.Ready != tc.ready || got.IsolationSupported != tc.supported || got.Message == "" {
				t.Fatalf("inspection: %+v %v", got, err)
			}
			if got.Ready && (got.AccountLabel != tc.email || got.AuthMode != "claude.ai" || got.NativeVersion != "2.1.278") {
				t.Fatalf("identity: %+v", got)
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
				if !strings.HasSuffix(call, "|"+config+"|unset|unset") || strings.Contains(call, "login") || strings.Contains(call, "-p ") {
					t.Fatal("inspection inherited owner auth or made an active call")
				}
			}
		})
	}
}

func TestClaudeInspectionDoesNotInitializeNativeConfig(t *testing.T) {
	config, _ := filepath.EvalSymlinks(t.TempDir())
	p := &claudePlatform{cli: "must-not-launch", configDir: config, connectionAccount: true}
	got, err := p.InspectConnection(t.Context())
	if err != nil || got.Ready || got.IsolationSupported || !got.SignInRequired || !strings.Contains(got.Message, "No Claude Code sign-in") {
		t.Fatalf("uninitialized: %+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(config, ".claude.json")); !os.IsNotExist(err) {
		t.Fatal("inspection initialized native account state")
	}
}

func TestClaudeInspectionRejectsNativeAuthOverridesWithoutCLI(t *testing.T) {
	for _, settings := range []string{`{"apiKeyHelper":"do-not-run"}`, `{"env":{"ANTHROPIC_API_KEY":"secret-not-for-output"}}`, `{"profile":"owner"}`, `not-json`} {
		dir := t.TempDir()
		config, _ := filepath.EvalSymlinks(dir)
		if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		p := &claudePlatform{cli: "never-execute", configDir: config, connectionAccount: true}
		got, err := p.InspectConnection(t.Context())
		if err != nil || got.Ready || got.IsolationSupported || strings.Contains(got.Message, "secret-not-for-output") {
			t.Fatalf("unsafe settings: %+v %v", got, err)
		}
	}
}
