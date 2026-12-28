package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/server"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// Authentication environment variables take precedence over command-line flags.
const (
	authPasswordEnv           = "OCMAN_AUTH_PASSWORD"
	opencodeServerPasswordEnv = "OPENCODE_SERVER_PASSWORD"
	authTrustLocalhostEnv     = "OCMAN_AUTH_TRUST_LOCALHOST"
	publicBaseURLEnv          = "OCMAN_PUBLIC_BASE_URL"
	insecureNoAuthEnv         = "OCMAN_INSECURE_NO_AUTH"
)

// resolveOpenCodePassword uses env > file > generated > disabled.
func resolveOpenCodePassword(fileValue string, generate bool) (string, error) {
	if value := strings.TrimRight(os.Getenv(opencodeServerPasswordEnv), "\r\n"); value != "" {
		return value, nil
	}
	if fileValue != "" {
		b, err := os.ReadFile(fileValue)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", fileValue, err)
		}
		return strings.TrimRight(string(b), " \t\r\n"), nil
	}
	if !generate {
		return "", nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating OpenCode server password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// validateListenExposure refuses a startup that would expose ocman's
// session-control API to anyone who can reach it. Only loopback binds are
// unauthenticated-safe; everything else needs a password or an opt-out.
//
// A public -public-base-url counts as exposure even on a loopback bind: it
// documents a reverse proxy in front of ocman, and every proxied request
// arrives from 127.0.0.1, so the loopback peer check is no credential.
//
// -auth-trust-localhost exempts every loopback peer from auth, the login
// limiter and the localhost-only route checks. Behind that same proxy every
// request is a loopback peer, so with any exposure a configured password
// protects nothing and counts as no auth at all.
func validateListenExposure(addr, publicBaseURL string, authConfigured, trustLocalhost, allowInsecure bool) error {
	if allowInsecure {
		return nil
	}
	exposed := !isLoopbackAddr(addr) || (publicBaseURL != "" && !baseURLIsLoopback(publicBaseURL))
	if authConfigured && trustLocalhost && exposed {
		return fmt.Errorf("refusing to run with -auth-trust-localhost (%s) while exposed via -addr %s or -public-base-url %q: "+
			"a reverse proxy makes every request look local, so trusting localhost disables the password for everyone. "+
			"Drop -auth-trust-localhost, bind to 127.0.0.1 with no public base URL, or pass -insecure-no-auth (%s=1) to override",
			authTrustLocalhostEnv, addr, publicBaseURL, insecureNoAuthEnv)
	}
	if authConfigured {
		return nil
	}
	if !isLoopbackAddr(addr) {
		return fmt.Errorf("refusing to listen on %s with no password configured: "+
			"anyone who can reach that address could drive your coding agents. "+
			"Set %s (or -auth-password-file), bind to 127.0.0.1, or pass -insecure-no-auth (%s=1) to override",
			addr, authPasswordEnv, insecureNoAuthEnv)
	}
	if publicBaseURL != "" && !baseURLIsLoopback(publicBaseURL) {
		return fmt.Errorf("refusing to run with -public-base-url %q and no password configured: "+
			"behind a reverse proxy every request looks local, so anyone who can reach that URL "+
			"could drive your coding agents. "+
			"Set %s (or -auth-password-file), or pass -insecure-no-auth (%s=1) to override",
			publicBaseURL, authPasswordEnv, insecureNoAuthEnv)
	}
	return nil
}

// baseURLIsLoopback reports whether a public base URL names a loopback
// host. The parsed hostname is classified on its own: the listener
// helper's last-colon port split would corrupt bracketed IPv6 literals.
// An unparseable or host-less value is non-loopback: checks fail closed.
func baseURLIsLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// resolveAuthPassword uses env > file > flag, preserving leading whitespace.
func resolveAuthPassword(flagValue, fileValue string) (string, error) {
	if v := authPasswordFromEnvironment(); v != "" {
		return v, nil
	}
	if fileValue != "" {
		b, err := os.ReadFile(fileValue)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", fileValue, err)
		}
		return strings.TrimRight(string(b), " \t\r\n"), nil
	}
	return flagValue, nil
}

func authPasswordFromEnvironment() string {
	return strings.TrimRight(os.Getenv(authPasswordEnv), "\r\n")
}

func buildAuth(ctx context.Context, stateDB *state.DB, flagValue, fileValue string, ttl time.Duration, addr string, trustLocalhostFlag bool) (*server.Auth, error) {
	password, err := resolveAuthPassword(flagValue, fileValue)
	if err != nil {
		return nil, err
	}
	if password == "" {
		return nil, nil
	}
	if flagValue != "" && authPasswordFromEnvironment() == "" && fileValue == "" && flagPresent(flag.CommandLine, os.Args[1:], "auth-password") {
		log.Warn("-auth-password exposes the password to other local users via ps; " + "prefer " + authPasswordEnv + " or -auth-password-file")
	}
	trustLocalhost := trustLocalhostFlag || parseBoolEnv(os.Getenv(authTrustLocalhostEnv))
	cfg, err := authConfig(ctx, stateDB, password, ttl, trustLocalhost)
	if err != nil {
		return nil, err
	}
	if !trustLocalhost && isLoopbackAddr(addr) {
		log.WithField("addr", addr).Info("auth required for all clients (incl. localhost) and -addr is loopback-only")
	}
	return server.NewAuth(cfg)
}

func authConfig(ctx context.Context, stateDB *state.DB, password string, ttl time.Duration, trustLocalhost bool) (server.AuthConfig, error) {
	hash, err := server.HashPassword(password)
	if err != nil {
		return server.AuthConfig{}, fmt.Errorf("hashing auth password: %w", err)
	}
	// Reuse the persisted secret so cookies survive restarts.
	secret, err := stateDB.AuthSecret(ctx)
	if err != nil {
		return server.AuthConfig{}, fmt.Errorf("loading auth secret: %w", err)
	}
	if len(secret) == 0 {
		secret, err = server.GenerateHMACKey()
		if err != nil {
			return server.AuthConfig{}, err
		}
		if err := stateDB.SetAuthSecret(ctx, secret); err != nil {
			return server.AuthConfig{}, fmt.Errorf("persisting auth secret: %w", err)
		}
	}
	epoch, err := loginEpoch(ctx, stateDB, password, hash)
	if err != nil {
		return server.AuthConfig{}, err
	}
	// The secret itself also encrypts remote tokens, so it is never rotated.
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("login-cookie\n" + epoch))
	return server.AuthConfig{PasswordHash: hash, HMACKey: mac.Sum(nil), CookieTTL: ttl, TrustLocalhost: trustLocalhost}, nil
}

// loginEpochSetting holds "<epoch> <bcrypt hash of the password it began with>".
const loginEpochSetting = "auth.login_epoch"

// loginEpoch names the period in which logins are valid. A new one begins when
// the password changes, also back to an earlier one, and ends every login.
func loginEpoch(ctx context.Context, stateDB *state.DB, password string, hash []byte) (string, error) {
	stored, _, err := stateDB.GetSetting(ctx, loginEpochSetting)
	if err != nil {
		return "", fmt.Errorf("loading login epoch: %w", err)
	}
	if epoch, startedWith, ok := strings.Cut(stored, " "); ok && server.PasswordMatches([]byte(startedWith), password) {
		return epoch, nil
	}
	epoch := rand.Text()
	if err := stateDB.SetSetting(ctx, loginEpochSetting, epoch+" "+string(hash)); err != nil {
		return "", fmt.Errorf("persisting login epoch: %w", err)
	}
	return epoch, nil
}

func parseBoolEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func isAppBundle() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.Contains(exe, ".app/Contents/MacOS/")
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
