package app

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolveAuthPassword_Precedence pins the env > file > flag
// ordering that the documentation promises. A regression here would
// silently let an operator think they're using one source while
// actually honoring another.
func TestResolveAuthPassword_Precedence(t *testing.T) {
	dir := t.TempDir()
	passwdFile := filepath.Join(dir, "passwd")
	if err := os.WriteFile(passwdFile, []byte("from-file\n"), 0o600); err != nil {
		t.Fatalf("write passwd: %v", err)
	}

	tests := []struct {
		name       string
		env        string // "" means unset
		fileValue  string
		flagValue  string
		want       string
		setEnvFlag bool // distinguishes "" from unset
	}{
		{"env wins over everything", "from-env", passwdFile, "from-flag", "from-env", true},
		{"file wins when env unset", "", passwdFile, "from-flag", "from-file", false},
		{"flag used when nothing else set", "", "", "from-flag", "from-flag", false},
		{"empty env treated as unset", "", passwdFile, "from-flag", "from-file", true},
		{"all empty returns empty", "", "", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setEnvFlag {
				t.Setenv(authPasswordEnv, tt.env)
			} else {
				os.Unsetenv(authPasswordEnv)
			}
			got, err := resolveAuthPassword(tt.flagValue, tt.fileValue)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEmbeddedSkillsUseActionContracts(t *testing.T) {
	skills := skillCatalog
	if _, found := skills["ocman-factory"]; found {
		t.Fatal("retired Factory skill still ships with core")
	}
	routinesSource := strings.ToLower(string(skills["ocman-routines"]))
	for _, required := range []string{"routines", `"action":"help"`, "schemas", "examples"} {
		if !strings.Contains(routinesSource, required) {
			t.Errorf("Routines skill is missing %q", required)
		}
	}
	sessionsSource := strings.ToLower(string(skills["ocman-sessions"]))
	for _, required := range []string{"sessions", `"action":"help"`, "read-only", "task", "subagent_type", "provider/model-id", "inherits", "`list`", "`search`", "`get`", `"action":"create"`, `"prompt":`} {
		if !strings.Contains(sessionsSource, required) {
			t.Errorf("Sessions skill is missing %q", required)
		}
	}
	for _, retired := range []string{"new_session", "await_session_result", "send_message_to_child"} {
		if strings.Contains(sessionsSource, retired) {
			t.Errorf("Sessions skill exposes retired action %q", retired)
		}
	}
	inboxSource := strings.ToLower(string(skills["ocman-inbox"]))
	for _, required := range []string{"inbox", `"action":"help"`, `"action":"send"`, `"title":`, `"action":"recall"`, `"item_id":`, "asynchronous", "blocked", "important failure", "routine progress", `"action":"list"`, `"action":"get"`, "preserve unread"} {
		if !strings.Contains(inboxSource, required) {
			t.Errorf("Inbox skill is missing %q", required)
		}
	}
	for _, forbidden := range []string{"read", "archive", "pin", "unpin"} {
		if strings.Contains(inboxSource, `"action":"`+forbidden+`"`) {
			t.Errorf("Inbox skill exposes unsupported action %q", forbidden)
		}
	}
	artifactsSource := strings.ToLower(string(skills["ocman-artifacts"]))
	for _, required := range []string{"artifacts", `"action":"help"`, `"action":"create"`, `"directory":`, "session_id", "screenshot", "permalink", "commit sha", "reading", `"action":"list"`, `"action":"get"`, `"artifact_id":`, "items[].url", "original folders", "next_cursor", "origin", "metadata"} {
		if !strings.Contains(artifactsSource, required) {
			t.Errorf("Artifacts skill is missing %q", required)
		}
	}
	if strings.Contains(artifactsSource, `"action":"delete"`) {
		t.Error("Artifacts skill exposes delete")
	}
	if len(skills) != 4 {
		t.Fatalf("embedded skill count = %d, want 4", len(skills))
	}
}

func TestEmbeddedSessionSkillPRWatchHandoff(t *testing.T) {
	// This tests the shipped instructions, not whether a model follows them.
	skill := strings.Join(strings.Fields(string(skillCatalog["ocman-sessions"])), " ")
	for _, tt := range []struct {
		name string
		rule string
	}{
		{"user review while CI is pending", "Even if CI is pending, call `unwatch` and verify `watching: false` before sending the handoff."},
		{"status update only", "Keep watching for a status update that asks nothing of the user."},
		{"user asked to keep monitoring", "Keep watching during user review only if the user explicitly asked you to keep monitoring."},
		{"uncertain cleanup", "A `linked` lookup confirms polling state only. Without a successful `unwatch` response, report that clearing pending notices is unconfirmed."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(skill, tt.rule) {
				t.Errorf("the bundled ocman-sessions skill is missing the rule: %s", tt.rule)
			}
		})
	}
}

func TestEmbeddedSessionSkillFileEmbeds(t *testing.T) {
	skill := strings.Join(strings.Fields(string(skillCatalog["ocman-sessions"])), " ")
	for _, rule := range []string{
		"Use `embed_file` in the same reply when the user asks to see",
		"absolute path on the session host",
		"under `/tmp` and macOS `/private/tmp`",
	} {
		if !strings.Contains(skill, rule) {
			t.Errorf("the bundled ocman-sessions skill is missing the rule: %s", rule)
		}
	}
}

func TestResolveOpenCodePassword(t *testing.T) {
	dir := t.TempDir()
	passwordFile := filepath.Join(dir, "opencode-password")
	if err := os.WriteFile(passwordFile, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(opencodeServerPasswordEnv, "from-env")
	got, err := resolveOpenCodePassword(passwordFile, true)
	if err != nil || got != "from-env" {
		t.Fatalf("env precedence: password=%q err=%v", got, err)
	}

	t.Setenv(opencodeServerPasswordEnv, "")
	got, err = resolveOpenCodePassword(passwordFile, true)
	if err != nil || got != "from-file" {
		t.Fatalf("file precedence: password=%q err=%v", got, err)
	}

	got, err = resolveOpenCodePassword("", true)
	if err != nil || got == "" {
		t.Fatalf("generated password: password empty=%v err=%v", got == "", err)
	}
	if _, err := base64.RawURLEncoding.DecodeString(got); err != nil {
		t.Fatalf("generated password is not raw URL-safe base64: %v", err)
	}

	got, err = resolveOpenCodePassword("", false)
	if err != nil || got != "" {
		t.Fatalf("disabled: password=%q err=%v", got, err)
	}
}

// TestResolveAuthPassword_FileMissing surfaces a clear error when
// -auth-password-file points at a file that doesn't exist, instead of
// silently falling through to the flag.
func TestResolveAuthPassword_FileMissing(t *testing.T) {
	os.Unsetenv(authPasswordEnv)
	_, err := resolveAuthPassword("from-flag", "/nonexistent/does/not/exist")
	if err == nil {
		t.Error("expected error for missing password file")
	}
}

// TestResolveAuthPassword_TrimsTrailingNewline ensures the common
// `echo secret > passwd` pattern produces the expected password.
func TestResolveAuthPassword_TrimsTrailingNewline(t *testing.T) {
	os.Unsetenv(authPasswordEnv)
	dir := t.TempDir()
	p := filepath.Join(dir, "passwd")
	if err := os.WriteFile(p, []byte("  secret\n\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := resolveAuthPassword("", p)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	// Leading whitespace preserved; trailing trimmed.
	if got != "  secret" {
		t.Errorf("got %q, want %q", got, "  secret")
	}
}

// TestParseBoolEnv covers the accepted truthy spellings and makes
// sure empty / garbage values stay falsy so OCMAN_AUTH_TRUST_LOCALHOST=
// doesn't accidentally enable the bypass.
func TestParseBoolEnv(t *testing.T) {
	truthy := []string{"1", "true", "TRUE", "True", "yes", "YES", "on", " on ", " 1\n"}
	for _, v := range truthy {
		if !parseBoolEnv(v) {
			t.Errorf("parseBoolEnv(%q) = false, want true", v)
		}
	}
	falsy := []string{"", " ", "0", "false", "no", "off", "maybe", "enable", "disabled"}
	for _, v := range falsy {
		if parseBoolEnv(v) {
			t.Errorf("parseBoolEnv(%q) = true, want false", v)
		}
	}
}

func TestValidateRemoteTransport(t *testing.T) {
	tests := []struct {
		name                  string
		listenAddr, cert, key string
		trustedOverlay        bool
		wantErr               bool
	}{
		{"remote disabled", "", "", "", false, false},
		{"TLS", "0.0.0.0:8230", "cert.pem", "key.pem", false, false},
		{"trusted overlay", "0.0.0.0:8230", "", "", true, false},
		{"accidental plaintext", "0.0.0.0:8230", "", "", false, true},
		{"certificate only", "0.0.0.0:8230", "cert.pem", "", false, true},
		{"key only", "0.0.0.0:8230", "", "key.pem", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRemoteTransport(tt.listenAddr, tt.cert, tt.key, tt.trustedOverlay)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateRemoteTransport() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestValidateListenExposure pins the startup refusal: a listener
// reachable from off-box with no password configured is an open remote
// control for the operator's coding agents, so ocman must refuse to
// start unless the operator explicitly opts out. A public
// -public-base-url counts as off-box exposure even on a loopback
// listener: behind a reverse proxy every request looks local.
func TestValidateListenExposure(t *testing.T) {
	tests := []struct {
		name           string
		addr           string
		baseURL        string
		authConfigured bool
		trustLocalhost bool
		allowInsecure  bool
		wantErr        bool
	}{
		{"loopback without auth still starts", "127.0.0.1:8228", "", false, false, false, false},
		{"loopback name without auth still starts", "localhost:8228", "", false, false, false, false},
		{"ipv6 loopback without auth still starts", "[::1]:8228", "", false, false, false, false},
		{"wildcard without auth refuses", "0.0.0.0:8228", "", false, false, false, true},
		{"bare port without auth refuses", ":8228", "", false, false, false, true},
		{"lan address without auth refuses", "192.168.1.10:8228", "", false, false, false, true},
		{"wildcard with auth starts", "0.0.0.0:8228", "", true, false, false, false},
		{"wildcard with explicit opt-out starts", "0.0.0.0:8228", "", false, false, true, false},
		{"loopback with loopback base url starts", "127.0.0.1:8228", "http://127.0.0.1:8228", false, false, false, false},
		{"loopback with localhost base url starts", "127.0.0.1:8228", "https://localhost:8443", false, false, false, false},
		{"loopback with public base url refuses", "127.0.0.1:8228", "https://ocman.example.ts.net", false, false, false, true},
		{"loopback with host-only base url refuses", "127.0.0.1:8228", "ocman.example.com", false, false, false, true},
		{"loopback with public base url and auth starts", "127.0.0.1:8228", "https://ocman.example.ts.net", true, false, false, false},
		{"loopback with public base url and opt-out starts", "127.0.0.1:8228", "https://ocman.example.ts.net", false, false, true, false},
		{"loopback with bracketed ipv6 loopback base url starts", "127.0.0.1:8228", "http://[::1]:8443", false, false, false, false},
		{"loopback with bare ipv6 loopback base url starts", "127.0.0.1:8228", "http://[::1]", false, false, false, false},
		{"loopback with ipv6 loopback range base url starts", "127.0.0.1:8228", "http://127.0.0.2:8228", false, false, false, false},
		{"loopback with localhost-suffixed base url starts", "127.0.0.1:8228", "https://ocman.localhost:8443", false, false, false, false},
		{"loopback with public ipv6 base url refuses", "127.0.0.1:8228", "https://[2001:db8::1]", false, false, false, true},
		{"loopback with ipv6-looking base url refuses", "127.0.0.1:8228", "https://[::1:123]", false, false, false, true},
		{"loopback with malformed base url refuses", "127.0.0.1:8228", "http://%zz", false, false, false, true},
		// Trusting localhost exempts every loopback peer, and a proxy makes
		// every request loopback: with exposure it is no authentication.
		{"loopback with auth and trust-localhost starts", "127.0.0.1:8228", "", true, true, false, false},
		{"loopback with auth, trust-localhost and loopback base url starts", "127.0.0.1:8228", "http://localhost:8228", true, true, false, false},
		{"wildcard with auth and trust-localhost refuses", "0.0.0.0:8228", "", true, true, false, true},
		{"loopback with public base url, auth and trust-localhost refuses", "127.0.0.1:8228", "https://ocman.example.ts.net", true, true, false, true},
		{"wildcard with auth, trust-localhost and opt-out starts", "0.0.0.0:8228", "", true, true, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateListenExposure(tt.addr, tt.baseURL, tt.authConfigured, tt.trustLocalhost, tt.allowInsecure)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateListenExposure(%q, %q, auth=%v, trust=%v, insecure=%v) error = %v, wantErr %v",
					tt.addr, tt.baseURL, tt.authConfigured, tt.trustLocalhost, tt.allowInsecure, err, tt.wantErr)
			}
			if tt.wantErr && !strings.Contains(err.Error(), "-insecure-no-auth") {
				t.Errorf("error must name the opt-out flag, got: %v", err)
			}
		})
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:8228", true},
		{"[::1]:8228", true},
		{"localhost:8228", true},
		{":8228", false}, // bare port binds every interface, not just loopback
		{"0.0.0.0:8228", false},
		{"192.168.1.10:8228", false},
		{"[2001:db8::1]:8228", false},
		{"127.0.0.2:8228", true},
		{"localhost", false}, // no port: fail closed
		{"localhost.evil.example:8228", false},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			if got := isLoopbackAddr(tt.addr); got != tt.want {
				t.Errorf("isLoopbackAddr(%q) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
}
