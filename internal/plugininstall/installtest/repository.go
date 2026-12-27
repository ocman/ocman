// Package installtest serves a plugin repository to installer tests: a real
// git repository reached through its https URL, and a fake GitHub API.
package installtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/plugininstall"
)

// Platform is the os/arch the fake installer pretends to run on.
const Platform = "testos/testarch"

// Repository is github.com/example/plugin. Git rewrites that URL to Dir.
type Repository struct {
	Dir       string
	Installer *plugininstall.Installer

	t        testing.TB
	mu       sync.Mutex
	status   int
	tag      string
	files    map[string]string
	requests int
}

// New creates an empty repository without a release.
func New(t *testing.T) *Repository {
	t.Helper()
	root := t.TempDir()
	r := &Repository{Dir: filepath.Join(root, "example", "plugin.git"), t: t}
	config := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(config, []byte("[url \"file://"+root+"/\"]\n\tinsteadOf = https://github.com/\n\tinsteadOf = https://git.example.org/\n[user]\n\tname = Test\n\temail = test@example.invalid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("init", "--quiet", "--initial-branch=main")
	server := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(server.Close)
	r.Installer = &plugininstall.Installer{API: server.URL, Client: server.Client(), Platform: Platform}
	return r
}

func (r *Repository) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.Getenv("GIT_CONFIG_GLOBAL"), "GIT_CONFIG_SYSTEM=" + os.DevNull}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// Commit writes files, commits them and returns the commit ID.
func (r *Repository) Commit(files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(r.Dir, name), []byte(content), 0o755); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "--all")
	r.git("commit", "--quiet", "--allow-empty", "--message=change")
	return r.git("rev-parse", "HEAD")
}

// Release tags the current commit and publishes assets as the latest release.
func (r *Repository) Release(tag string, assets map[string]string) {
	r.t.Helper()
	r.git("tag", "--annotate", "--message=release", tag)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tag, r.files = tag, assets
}

// Checksums is a checksums.txt for assets.
func Checksums(assets map[string]string) string {
	var out strings.Builder
	for name, content := range assets {
		sum := sha256.Sum256([]byte(content))
		out.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	return out.String()
}

// FailAPI makes the GitHub API answer with status; zero restores it.
func (r *Repository) FailAPI(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

// Requests counts the release lookups so far.
func (r *Repository) Requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests
}

func (r *Repository) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name, ok := strings.CutPrefix(req.URL.Path, "/assets/"); ok {
		content, exists := r.files[name]
		if !exists {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write([]byte(content))
		return
	}
	r.requests++
	if r.status != 0 {
		w.WriteHeader(r.status)
		return
	}
	if req.URL.Path != "/repos/example/plugin/releases/latest" || r.tag == "" {
		http.NotFound(w, req)
		return
	}
	assets := []map[string]string{}
	for name := range r.files {
		assets = append(assets, map[string]string{"name": name, "browser_download_url": "http://" + req.Host + "/assets/" + name})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": r.tag, "assets": assets})
}
