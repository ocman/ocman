package plugininstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/pluginmanifest"
)

const (
	// MethodRelease downloads a GitHub release asset; MethodSource builds a
	// temporary clone with the manifest's build command; MethodCheckout runs
	// that command in the user's own checkout.
	MethodRelease  = "release"
	MethodSource   = "source"
	MethodCheckout = "checkout"

	checksumsAsset  = "checksums.txt"
	maxExecutable   = 512 << 20
	cloneTimeout    = 5 * time.Minute
	buildTimeout    = 20 * time.Minute
	downloadTimeout = 10 * time.Minute
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Plan is what a user reviews before anything from the repository runs.
type Plan struct {
	Source   string                  `json:"source"`
	Manifest pluginmanifest.Manifest `json:"manifest"`
	Version  string                  `json:"version"`
	Commit   string                  `json:"commit"`
	Method   string                  `json:"method"`
	// Checksum is the release asset's SHA-256; a source build has none yet.
	Checksum string `json:"checksum,omitempty"`
	// Fallback explains why a source build replaces a release download.
	Fallback string `json:"fallback,omitempty"`
	// Review identifies everything above. Installing requires the same value,
	// so a source that changed after the review is not installed.
	Review string `json:"review"`
	// MissingTools are build requirements absent from this machine.
	MissingTools []string `json:"missingTools,omitempty"`
}

// Prepared is a plan with its checkout. Close removes a temporary clone, never
// the user's own checkout.
type Prepared struct {
	Plan
	installer *Installer
	checkout  string
	temporary string // empty for a local checkout
	assetURL  string
}

func (p *Prepared) Close() {
	if p.temporary != "" {
		_ = os.RemoveAll(p.temporary)
	}
}

// Prepare clones the latest revision, or reads a local checkout, and plans its
// installation. It reads the manifest but executes nothing from the source.
func (i *Installer) Prepare(ctx context.Context, source Source) (*Prepared, error) {
	latest, err := i.Latest(ctx, source)
	if err != nil {
		return nil, err
	}
	if source.Local() {
		p := &Prepared{installer: i, checkout: source.URL, Plan: Plan{Source: source.URL, Version: latest.Version, Commit: latest.Commit}}
		if err := p.planCheckout(ctx); err != nil {
			return nil, err
		}
		return p, nil
	}
	dir, err := os.MkdirTemp("", "ocman-plugin-source-")
	if err != nil {
		return nil, err
	}
	p := &Prepared{installer: i, temporary: dir, checkout: filepath.Join(dir, "source"), Plan: Plan{Source: source.URL, Version: latest.Version}}
	if err := p.plan(ctx, latest); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Prepared) plan(ctx context.Context, latest Latest) error {
	cloneCtx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	args := []string{"clone", "--quiet", "--depth=1", "--single-branch"}
	if latest.release != nil {
		args = append(args, "--branch="+latest.Version)
	}
	if err := gitexec.Command(cloneCtx, append(args, "--", p.Source, p.checkout)...).Run(); err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin source clone failed")
		return Error("Could not clone the repository. Check this machine's git access to it.")
	}
	head, err := gitexec.Command(ctx, "-C", p.checkout, "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	p.Commit = strings.TrimSpace(string(head))
	if latest.release == nil {
		p.Version = p.Commit[:min(12, len(p.Commit))]
	}
	if err := p.loadManifest(); err != nil {
		return err
	}
	if err := p.chooseMethod(ctx, latest.release); err != nil {
		return err
	}
	return p.finish()
}

// planCheckout plans a build in the user's own checkout, uncommitted changes
// included.
func (p *Prepared) planCheckout(ctx context.Context) error {
	if err := p.loadManifest(); err != nil {
		return err
	}
	if p.Manifest.Build == nil {
		return Error(pluginmanifest.Filename + " has no build command.")
	}
	p.Method = MethodCheckout
	// An earlier build's output is not a change to the source.
	out, err := gitexec.Command(ctx, "-C", p.checkout, "status", "--porcelain", "--", ".", ":(exclude,literal)"+p.Manifest.Build.Output).Output()
	if err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin checkout status failed")
		return Error("Could not read the state of the checkout.")
	}
	if len(out) > 0 {
		p.Version += "-modified"
	}
	return p.finish()
}

func (p *Prepared) loadManifest() (err error) {
	if p.Manifest, err = readManifest(p.checkout); err != nil {
		return err
	}
	if !p.Manifest.Supports(p.installer.Platform) {
		return Error(fmt.Sprintf("%s does not support this machine (%s).", p.Manifest.Name, p.installer.Platform))
	}
	return nil
}

// finish fingerprints the plan and looks for the build's tools.
func (p *Prepared) finish() error {
	reviewed, err := json.Marshal(p.Plan)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(reviewed)
	p.Review = hex.EncodeToString(sum[:])
	if p.Method != MethodRelease {
		for _, tool := range p.Manifest.Build.Requires {
			if _, err := exec.LookPath(tool); err != nil {
				p.MissingTools = append(p.MissingTools, tool)
			}
		}
	}
	return nil
}

func readManifest(checkout string) (pluginmanifest.Manifest, error) {
	path := filepath.Join(checkout, pluginmanifest.Filename)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return pluginmanifest.Manifest{}, Error("There is no " + pluginmanifest.Filename + " in the root of this source.")
	}
	f, err := os.Open(path)
	if err != nil {
		return pluginmanifest.Manifest{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, pluginmanifest.MaxBytes+1))
	if err != nil {
		return pluginmanifest.Manifest{}, err
	}
	m, err := pluginmanifest.Parse(data)
	if err != nil {
		return m, Error(err.Error())
	}
	return m, nil
}

// chooseMethod uses the release when it holds a verifiable executable for this
// machine, and otherwise the manifest's build.
func (p *Prepared) chooseMethod(ctx context.Context, r *release) error {
	asset := p.Manifest.Executable + "-" + strings.ReplaceAll(p.installer.Platform, "/", "-")
	switch {
	case r == nil:
		p.Fallback = "The repository has no GitHub release."
	case r.asset(asset) == "":
		p.Fallback = fmt.Sprintf("Release %s has no %s.", r.Tag, asset)
	case r.asset(checksumsAsset) == "":
		p.Fallback = fmt.Sprintf("Release %s has no %s.", r.Tag, checksumsAsset)
	default:
		checksum, err := p.releaseChecksum(ctx, r.asset(checksumsAsset), asset)
		if err != nil {
			return err
		}
		if checksum != "" {
			p.Method, p.Checksum, p.assetURL = MethodRelease, checksum, r.asset(asset)
			return nil
		}
		p.Fallback = fmt.Sprintf("Release %s has no checksum for %s.", r.Tag, asset)
	}
	if p.Manifest.Build == nil {
		return Error(p.Fallback + " " + pluginmanifest.Filename + " has no build command to use instead.")
	}
	p.Method = MethodSource
	return nil
}

func (p *Prepared) releaseChecksum(ctx context.Context, address, asset string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	failed := Error("Could not download the release checksums. Try again later.")
	body, err := p.installer.get(ctx, address)
	if err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin checksum download failed")
		return "", failed
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin checksum download failed")
		return "", failed
	}
	checksum, ok := findChecksum(string(data), asset)
	if len(data) > maxResponse || !ok {
		return "", Error("The release's " + checksumsAsset + " is not valid for " + asset + ". Nothing was installed.")
	}
	return checksum, nil
}

// findChecksum returns asset's entry in sha256sum output, or "" when no line
// names it. A line that names it in any other form is not ok: treating it as
// absent would offer a build in place of a verified download.
func findChecksum(data, asset string) (checksum string, ok bool) {
	for line := range strings.Lines(data) {
		fields := strings.Fields(line)
		if !slices.ContainsFunc(fields, func(field string) bool { return strings.Trim(field, "*()./") == asset }) {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != asset || !sha256Hex.MatchString(sum) ||
			checksum != "" && checksum != sum {
			return "", false
		}
		checksum = sum
	}
	return checksum, true
}

// Stage writes the planned executable into dir under its installed name and
// returns its path. Build output goes to output.
func (p *Prepared) Stage(ctx context.Context, dir string, output io.Writer) (string, error) {
	path := filepath.Join(dir, p.Manifest.Executable)
	if p.Method == MethodRelease {
		return path, p.download(ctx, path)
	}
	built, err := p.build(ctx, output)
	if err != nil {
		return "", err
	}
	f, err := os.Open(built)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = writeExecutable(path, f)
	return path, err
}

func (p *Prepared) download(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	failed := Error("Could not download the release. Try again later.")
	body, err := p.installer.get(ctx, p.assetURL)
	if err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin release download failed")
		return failed
	}
	defer body.Close()
	checksum, err := writeExecutable(path, body)
	if err != nil {
		log.WithError(err).WithField("source", p.Source).Warn("plugin release download failed")
		return failed
	}
	// A wrong checksum is never a reason to build instead: the release may
	// have been tampered with.
	if checksum != p.Checksum {
		return Error("The downloaded file does not match the release checksum. Nothing was installed.")
	}
	return nil
}

func (p *Prepared) build(ctx context.Context, output io.Writer) (string, error) {
	if len(p.MissingTools) > 0 {
		return "", Error("Building needs tools that are not installed on this machine: " + strings.Join(p.MissingTools, ", ") + ".")
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	b := p.Manifest.Build
	cmd := exec.CommandContext(ctx, b.Command[0], b.Command[1:]...)
	cmd.Dir = p.checkout
	cmd.Env = buildEnv(os.Environ())
	cmd.Stdout, cmd.Stderr = output, output
	// Stop the compilers a build tool started along with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	// Only a local checkout can hold the output of an earlier build.
	before, _ := os.Stat(filepath.Join(p.checkout, b.Output))
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", Error("The build took too long and was stopped.")
		}
		return "", Error("The build failed. See the build output.")
	}
	missing := Error("The build did not produce " + b.Output + ".")
	root, err := filepath.EvalSymlinks(p.checkout)
	if err != nil {
		return "", err
	}
	built, err := filepath.EvalSymlinks(filepath.Join(root, b.Output))
	if err != nil {
		return "", missing
	}
	inside, err := filepath.Rel(root, built)
	info, statErr := os.Stat(built)
	if err != nil || statErr != nil || !filepath.IsLocal(inside) || !info.Mode().IsRegular() {
		return "", missing
	}
	if p.Method == MethodCheckout && before != nil && os.SameFile(before, info) && before.Size() == info.Size() && before.ModTime().Equal(info.ModTime()) {
		// Normal when an incremental build has nothing to do, so not an error.
		_, _ = fmt.Fprintf(output, "\nocman: the build did not change %s. The existing file is used.\n", b.Output)
	}
	return built, nil
}

// buildEnv keeps what compilers and package managers need. Ocman's own
// environment can hold credentials that a build has no use for.
func buildEnv(environ []string) []string {
	keep := map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "TMPDIR": true, "LANG": true,
		"GOPATH": true, "GOCACHE": true, "GOMODCACHE": true, "GOPROXY": true, "GOPRIVATE": true, "GONOSUMDB": true, "GOTOOLCHAIN": true,
		"PNPM_HOME": true, "CARGO_HOME": true, "RUSTUP_HOME": true, "DEVELOPER_DIR": true, "SDKROOT": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "http_proxy": true, "https_proxy": true, "no_proxy": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	}
	env := []string{"CI=1", "GIT_TERMINAL_PROMPT=0"}
	for _, entry := range environ {
		key, _, _ := strings.Cut(entry, "=")
		if keep[key] || strings.HasPrefix(key, "LC_") || strings.HasPrefix(key, "XDG_") {
			env = append(env, entry)
		}
	}
	return env
}

// writeExecutable copies a bounded file and returns its SHA-256.
func writeExecutable(path string, from io.Reader) (string, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(from, maxExecutable+1))
	if err != nil {
		return "", err
	}
	if n > maxExecutable {
		return "", Error("The plugin executable is too large.")
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), f.Close()
}
