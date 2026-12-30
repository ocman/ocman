package plugininstall_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/plugininstall"
	"github.com/ocman/ocman/internal/plugininstall/installtest"
)

const (
	base = "schema: 1\nid: org.example.plugin\nname: Example\ndescription: An example.\nexecutable: ocman-plugin-example\n"
	// The asset name for installtest.Platform.
	asset = "ocman-plugin-example-testos-testarch"
)

func manifest(build string) string {
	return base + "build:\n  command: [sh, build.sh]\n" + build
}

func source(t *testing.T) plugininstall.Source {
	t.Helper()
	s, err := plugininstall.ParseSource("example/plugin")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func prepare(t *testing.T, r *installtest.Repository) *plugininstall.Prepared {
	t.Helper()
	p, err := r.Installer.Prepare(t.Context(), source(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestParseSource(t *testing.T) {
	for raw, want := range map[string]string{
		"example/plugin":                                "https://github.com/example/plugin.git",
		" https://github.com/example/plugin/ ":          "https://github.com/example/plugin.git",
		"https://www.github.com/example/plugin.git":     "https://github.com/example/plugin.git",
		"https://github.com/example/plugin/releases/v1": "https://github.com/example/plugin.git",
		"https://git.example.org/team/plugin":           "https://git.example.org/team/plugin",
		"https://GIT.example.org:8443/team/plugin.git":  "https://git.example.org:8443/team/plugin.git",
		"https://git.example.org/a%20b/c%3Fd%23e%2Ff":   "https://git.example.org/a%20b/c%3Fd%23e%2Ff",
		"https://git.example.org/100%25/plugin/":        "https://git.example.org/100%25/plugin/",
	} {
		got, err := plugininstall.ParseSource(raw)
		if err != nil || got.URL != want {
			t.Errorf("ParseSource(%q) = %q, %v", raw, got.URL, err)
		}
		// The review step sends the normalized URL back.
		if again, err := plugininstall.ParseSource(got.URL); err != nil || again != got {
			t.Errorf("ParseSource(%q) = %+v, %v, want %+v", got.URL, again, err, got)
		}
	}
	for _, raw := range []string{"", "plugin", "http://github.com/a/b", "file:///tmp/x", "ext::sh -c id", "git@github.com:a/b", "-x/y",
		"https://user:secret@example.org/a", "https://example.org/a?token=1", "https://example.org/", "https://github.com/only", "https://example.org/a?",
		"https://example.org/" + strings.Repeat("é", 200)} {
		if got, err := plugininstall.ParseSource(raw); err == nil {
			t.Errorf("ParseSource(%q) accepted %q", raw, got.URL)
		}
	}
}

func TestReleaseIsDownloadedAndVerified(t *testing.T) {
	r := installtest.New(t)
	commit := r.Commit(map[string]string{"ocman-plugin.yaml": base})
	assets := map[string]string{asset: "binary"}
	assets["checksums.txt"] = installtest.Checksums(assets)
	r.Release("v1.0.0", assets)
	r.Commit(map[string]string{"unreleased": "later work"})

	p := prepare(t, r)
	if p.Method != plugininstall.MethodRelease || p.Version != "v1.0.0" || p.Commit != commit || p.Fallback != "" {
		t.Fatalf("plan = %+v", p.Plan)
	}
	path, err := p.Stage(t.Context(), t.TempDir(), os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	info, _ := os.Stat(path)
	if string(data) != "binary" || info.Mode().Perm()&0o100 == 0 || filepath.Base(path) != "ocman-plugin-example" {
		t.Fatalf("staged %s %v %q", path, info.Mode(), data)
	}
	latest, err := r.Installer.Latest(t.Context(), source(t))
	if err != nil || latest.Commit != commit {
		t.Fatalf("latest = %+v, %v, want the tagged commit %s", latest, err, commit)
	}
}

// A tampered download must fail outright, not fall back to a build.
func TestReleaseChecksumMismatchIsRefused(t *testing.T) {
	r := installtest.New(t)
	r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "echo built > ocman-plugin-example"})
	r.Release("v1", map[string]string{asset: "tampered", "checksums.txt": installtest.Checksums(map[string]string{asset: "original"})})
	_, err := prepare(t, r).Stage(t.Context(), t.TempDir(), os.Stderr)
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("error = %v", err)
	}
}

func TestUnusableReleaseFallsBackToSource(t *testing.T) {
	for name, tt := range map[string]struct {
		assets map[string]string
		want   string
	}{
		"no release":   {nil, "no GitHub release"},
		"no asset":     {map[string]string{"checksums.txt": ""}, "has no " + asset},
		"no checksums": {map[string]string{asset: "binary"}, "has no checksums.txt"},
		"no checksum":  {map[string]string{asset: "binary", "checksums.txt": "nothing here\n"}, "no checksum for"},
	} {
		t.Run(name, func(t *testing.T) {
			r := installtest.New(t)
			r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "echo compiling; echo built > ocman-plugin-example"})
			if tt.assets != nil {
				r.Release("v1", tt.assets)
			}
			p := prepare(t, r)
			if p.Method != plugininstall.MethodSource || p.Checksum != "" || !strings.Contains(p.Fallback, tt.want) {
				t.Fatalf("plan = %+v", p.Plan)
			}
			var output bytes.Buffer
			path, err := p.Stage(t.Context(), t.TempDir(), &output)
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(path); string(data) != "built\n" || output.String() != "compiling\n" {
				t.Fatalf("built %q, output %q", data, output.String())
			}
		})
	}
}

// Only a complete, readable checksums.txt can prove that an entry is absent.
func TestInvalidChecksumsAreRefused(t *testing.T) {
	sum := strings.Repeat("a", 64)
	for name, checksums := range map[string]string{
		"short checksum":   "abc123  " + asset + "\n",
		"no checksum":      asset + "\n",
		"extra field":      sum + "  " + asset + " extra\n",
		"other format":     "SHA256 (" + asset + ") = " + sum + "\n",
		"relative path":    sum + "  ./" + asset + "\n",
		"conflicting":      sum + "  " + asset + "\n" + strings.Repeat("b", 64) + "  " + asset + "\n",
		"oversized":        strings.Repeat("filler\n", 4<<20/7+1) + sum + "  " + asset + "\n",
		"malformed second": sum + "  " + asset + "\nabc *" + asset + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := installtest.New(t)
			r.Commit(map[string]string{"ocman-plugin.yaml": manifest("")})
			r.Release("v1", map[string]string{asset: "binary", "checksums.txt": checksums})
			p, err := r.Installer.Prepare(t.Context(), source(t))
			if err == nil {
				p.Close()
				t.Fatalf("offered %+v", p.Plan)
			}
			if !strings.Contains(err.Error(), "checksums.txt is not valid") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestOtherHostsBuildTheDefaultBranch(t *testing.T) {
	r := installtest.New(t)
	commit := r.Commit(map[string]string{"ocman-plugin.yaml": manifest("")})
	s, err := plugininstall.ParseSource("https://git.example.org/example/plugin")
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.Installer.Prepare(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Method != plugininstall.MethodSource || p.Commit != commit || p.Version != commit[:12] {
		t.Fatalf("plan = %+v", p.Plan)
	}
}

func TestPrepareRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		files  map[string]string
		status int
		want   string
	}{
		"no manifest":      {map[string]string{"README": "x"}, 0, "no ocman-plugin.yaml"},
		"invalid manifest": {map[string]string{"ocman-plugin.yaml": "schema: 1"}, 0, "id is missing"},
		"platform":         {map[string]string{"ocman-plugin.yaml": base + "platforms: [plan9/mips]\n"}, 0, "does not support this machine"},
		"no build":         {map[string]string{"ocman-plugin.yaml": base}, 0, "no build command"},
		// Only a definite 404 may turn a release install into a build.
		"rate limit": {map[string]string{"ocman-plugin.yaml": manifest("")}, http.StatusForbidden, "limiting requests"},
		"outage":     {map[string]string{"ocman-plugin.yaml": manifest("")}, http.StatusBadGateway, "Could not read the latest"},
	} {
		t.Run(name, func(t *testing.T) {
			r := installtest.New(t)
			r.Commit(tt.files)
			r.FailAPI(tt.status)
			_, err := r.Installer.Prepare(t.Context(), source(t))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		r := installtest.New(t)
		if err := os.RemoveAll(r.Dir); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Installer.Prepare(t.Context(), source(t)); err == nil || !strings.Contains(err.Error(), "Could not read the repository") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestReviewChangesWithTheSource(t *testing.T) {
	r := installtest.New(t)
	r.Commit(map[string]string{"ocman-plugin.yaml": manifest("")})
	first, again := prepare(t, r).Review, prepare(t, r).Review
	r.Commit(map[string]string{"main.go": "changed"})
	if changed := prepare(t, r).Review; first != again || changed == first {
		t.Fatalf("reviews: %s %s %s", first, again, changed)
	}
}

func TestBuildFailures(t *testing.T) {
	for name, tt := range map[string]struct{ build, script, want string }{
		"exit":         {"", "exit 3", "build failed"},
		"no output":    {"", "true", "did not produce"},
		"escape":       {"", "ln -s /bin/sh ocman-plugin-example", "did not produce"},
		"missing tool": {"  requires: [ocman-test-missing-tool]\n", "true", "ocman-test-missing-tool"},
	} {
		t.Run(name, func(t *testing.T) {
			r := installtest.New(t)
			r.Commit(map[string]string{"ocman-plugin.yaml": manifest(tt.build), "build.sh": tt.script})
			_, err := prepare(t, r).Stage(t.Context(), t.TempDir(), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBuildDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("OCMAN_AUTH_PASSWORD", "hunter2")
	r := installtest.New(t)
	r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "env > ocman-plugin-example"})
	path, err := prepare(t, r).Stage(t.Context(), t.TempDir(), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "hunter2") || !slices.Contains(strings.Split(string(data), "\n"), "CI=1") {
		t.Fatalf("build environment:\n%s", data)
	}
}

func TestBuildStopsWithItsChildren(t *testing.T) {
	r := installtest.New(t)
	r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "sleep 60 & echo ready; wait"})
	p := prepare(t, r)
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Now()
	_, err := p.Stage(ctx, t.TempDir(), writer(func([]byte) { cancel() }))
	if err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("stopped after %v: %v", time.Since(start), err)
	}
}

type writer func([]byte)

func (w writer) Write(p []byte) (int, error) { w(p); return len(p), nil }

func TestParseSourceAcceptsLocalCheckout(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for raw, want := range map[string]string{"~/src/plugin/": "/home/me/src/plugin", " /src/a/../plugin ": "/src/plugin"} {
		got, err := plugininstall.ParseSource(raw)
		if err != nil || got.URL != want || !got.Local() {
			t.Errorf("ParseSource(%q) = %+v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"./plugin", "~other/plugin", "/src/a\nb", "/" + strings.Repeat("x", 500)} {
		if got, err := plugininstall.ParseSource(raw); err == nil {
			t.Errorf("ParseSource(%q) accepted %q", raw, got.URL)
		}
	}
	if source(t).Local() {
		t.Error("a repository is not local")
	}
}

func TestLocalCheckoutIsBuiltInPlace(t *testing.T) {
	r := installtest.New(t)
	commit := r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "cp input ocman-plugin-example\n", "input": "one"})
	local, err := plugininstall.ParseSource(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	build := func(wantVersion, wantContent string) string {
		t.Helper()
		p, err := r.Installer.Prepare(t.Context(), local)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if p.Method != plugininstall.MethodCheckout || p.Commit != commit || p.Version != wantVersion {
			t.Fatalf("plan = %+v, want version %s", p.Plan, wantVersion)
		}
		path, err := p.Stage(t.Context(), t.TempDir(), os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != wantContent {
			t.Fatalf("built %q, want %q", data, wantContent)
		}
		return p.Review
	}
	first := build(commit[:12], "one")
	// The first build's untracked output is not a change.
	if again := build(commit[:12], "one"); again != first {
		t.Fatal("an unchanged checkout needs a new review")
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "input"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if edited := build(commit[:12]+"-modified", "two"); edited == first {
		t.Fatal("an edited checkout kept its review")
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "input")); err != nil {
		t.Fatalf("the checkout was removed: %v", err)
	}
	if r.Requests() != 0 {
		t.Fatal("a local build asked GitHub")
	}
}

func TestUnusableLocalCheckout(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		want  string
	}{
		"not git":     {nil, "not a Git checkout"},
		"no manifest": {map[string]string{"x": ""}, "no ocman-plugin.yaml"},
		"no build":    {map[string]string{"ocman-plugin.yaml": base}, "no build command"},
		"platform":    {map[string]string{"ocman-plugin.yaml": manifest("") + "platforms: [other/arch]\n"}, "does not support"},
	} {
		t.Run(name, func(t *testing.T) {
			r := installtest.New(t)
			dir := t.TempDir()
			if tt.files != nil {
				r.Commit(tt.files)
				dir = r.Dir
			}
			local, err := plugininstall.ParseSource(dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Installer.Prepare(t.Context(), local); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

// An incremental build may have nothing to do, so an old executable is
// installed, but the user is told.
func TestLocalCheckoutReportsReusedOutput(t *testing.T) {
	r := installtest.New(t)
	r.Commit(map[string]string{"ocman-plugin.yaml": manifest(""), "build.sh": "[ -e ocman-plugin-example ] || echo built > ocman-plugin-example\n"})
	local, err := plugininstall.ParseSource(r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, reused := range []bool{false, true} {
		p, err := r.Installer.Prepare(t.Context(), local)
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		if _, err := p.Stage(t.Context(), t.TempDir(), &output); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(output.String(), "did not change ocman-plugin-example"); got != reused {
			t.Fatalf("reused = %v, want %v; output %q", got, reused, output.String())
		}
	}
}
