package app

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

const profilerStarted = "Go profile listener started"

func profilingChild(t *testing.T, addr string, env ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProfilingListener$")
	cmd.Env = testutil.IsolatedEnv(append([]string{"OCMAN_TEST_PROFILING_ADDR=" + addr, "HOME=" + root,
		"XDG_CONFIG_HOME=" + root, "XDG_DATA_HOME=" + root, "OCMAN_CONFIG=" + filepath.Join(root, "config.yaml"),
		"OCMAN_STATE_DB=" + filepath.Join(root, "state.db"), "OCMAN_PLUGIN_DIR=" + root, "OPENCODE_DB=",
		"OTEL_EXPORTER_OTLP_ENDPOINT=", "WAILS_BINDINGS="}, env...)...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	return cmd, &out
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func fetch(url string) (int, string, error) {
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(url)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

func waitReady(addr string) bool {
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, body, err := fetch("http://" + addr + "/api/startup"); err == nil && strings.Contains(body, `"ready"`) {
			return true
		}
	}
	return false
}

func TestProfilingListener(t *testing.T) {
	if addr := os.Getenv("OCMAN_TEST_PROFILING_ADDR"); addr != "" {
		flag.CommandLine = flag.NewFlagSet("ocman", flag.ExitOnError)
		os.Args = []string{"ocman", "-addr=" + addr, "-mcp-addr=", "-log-file=off"}
		Run("test", skillCatalog)
		return
	}
	for _, enabled := range []bool{false, true} {
		name := "disabled by default"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			addr, profiler := freeAddr(t), freeAddr(t)
			var env []string
			if enabled {
				env = []string{"OCMAN_PPROF_ADDR=" + profiler}
			}
			cmd, out := profilingChild(t, addr, env...)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ready := waitReady(addr)
			if ready {
				// The main server answers profile paths like any unknown path.
				wantCode, want, _ := fetch("http://" + addr + "/debug/unknown")
				for _, path := range []string{"heap", "goroutine", "profile?seconds=1"} {
					code, body, err := fetch("http://" + addr + "/debug/pprof/" + path)
					if err != nil || code != wantCode || body != want {
						t.Errorf("main server treats %s specially: %d %v", path, code, err)
					}
				}
				code, body, err := fetch("http://" + profiler + "/debug/pprof/goroutine?debug=1")
				if enabled && (err != nil || code != http.StatusOK || !strings.Contains(body, "internal/app.run")) {
					t.Errorf("profile: %d %v", code, err)
				}
				if !enabled && err == nil {
					t.Error("profile listener is up without being enabled")
				}
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			err := cmd.Wait()
			if !ready || err != nil {
				t.Fatalf("ready=%v, exit %v:\n%s", ready, err, out)
			}
			if got := strings.Contains(out.String(), profilerStarted); got != enabled {
				t.Fatalf("listener started = %v, want %v:\n%s", got, enabled, out)
			}
		})
	}
	t.Run("application ports win", func(t *testing.T) {
		addr := freeAddr(t)
		cmd, out := profilingChild(t, addr, "OCMAN_PPROF_ADDR="+addr)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ready := waitReady(addr)
		_ = cmd.Process.Signal(syscall.SIGTERM)
		err := cmd.Wait()
		if !ready || err != nil || strings.Contains(out.String(), profilerStarted) {
			t.Fatalf("ready=%v, exit %v:\n%s", ready, err, out)
		}
	})
	t.Run("non-loopback address", func(t *testing.T) {
		cmd, out := profilingChild(t, freeAddr(t), "OCMAN_PPROF_ADDR=0.0.0.0:0")
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out.String(), "refusing -pprof-addr") {
			t.Fatalf("want a refused start, got %v:\n%s", err, out)
		}
	})
}

func TestApplicationAddrsSkipRemoteInDesktopMode(t *testing.T) {
	for gui, want := range map[bool]string{false: "http mcp remote", true: "http mcp"} {
		if got := strings.Join(applicationAddrs(gui, "http", "mcp", "remote"), " "); got != want {
			t.Errorf("gui=%v: %q, want %q", gui, got, want)
		}
	}
}

// Importing net/http/pprof anywhere in ocman would register handlers, including
// the command line, on the default mux.
func TestDefaultMuxHasNoProfiles(t *testing.T) {
	_, pattern := http.DefaultServeMux.Handler(httptest.NewRequest(http.MethodGet, "/debug/pprof/cmdline", nil))
	if pattern != "" {
		t.Fatalf("http.DefaultServeMux serves %q", pattern)
	}
}
