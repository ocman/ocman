// Package plugininstall obtains a plugin executable from its repository. It
// prefers the repository's latest GitHub release and otherwise builds a
// checkout. It never runs, places or enables a plugin; pluginsmod does that.
package plugininstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/gitexec"
)

// Error is a failure whose text is written by ocman and safe to show. Other
// errors must be logged and reported generically.
type Error string

func (e Error) Error() string { return string(e) }

var (
	githubRepo = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	commitID   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

const (
	resolveTimeout = time.Minute
	maxURL         = 500
	maxResponse    = 4 << 20
)

// Source is a normalized plugin repository.
type Source struct {
	URL    string // https clone URL
	github string // owner/name when hosted on github.com
}

// ParseSource accepts owner/name for GitHub, or any https repository URL.
// Credentials belong in the machine's git credential helper, never in the URL.
func ParseSource(raw string) (Source, error) {
	raw = strings.TrimSpace(raw)
	if githubRepo.MatchString(raw) {
		raw = "https://github.com/" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxURL || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return Source{}, Error("Enter an https repository URL, or owner/name for GitHub.")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return Source{}, Error("The repository URL must not contain credentials, a query or a fragment.")
	}
	u.Host = strings.ToLower(u.Host)
	if u.Host != "github.com" && u.Host != "www.github.com" {
		// Other hosts may serve any path, so keep it and its escaping. Escaping
		// can lengthen the URL past what the review step may send back.
		source := Source{URL: u.String()}
		if len(source.URL) > maxURL {
			return Source{}, Error("The repository URL is too long.")
		}
		return source, nil
	}
	path := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	// Accept links to a page inside the repository, such as its releases.
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 || !githubRepo.MatchString(parts[0]+"/"+parts[1]) {
		return Source{}, Error("That is not a GitHub repository URL.")
	}
	repo := parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
	return Source{URL: "https://github.com/" + repo + ".git", github: repo}, nil
}

// Installer resolves and fetches plugins. The zero value is not usable.
type Installer struct {
	API      string // GitHub API base
	Client   *http.Client
	Platform string // os/arch
}

type releaseAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

type release struct {
	Tag    string         `json:"tag_name"`
	Assets []releaseAsset `json:"assets"`
}

func (r *release) asset(name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL
		}
	}
	return ""
}

// Latest is the newest installable revision of a source.
type Latest struct {
	Version string // release tag, or a short commit
	Commit  string
	release *release // nil when the repository has no release
}

// Newer reports whether l differs from an installed version and commit. A
// release is a new version even at the same commit: a source install gains its
// first download that way. Without releases only the commit identifies one.
func (l Latest) Newer(version, commit string) bool {
	return l.Commit != commit || l.release != nil && l.Version != version
}

// Latest finds the latest GitHub release, or the default branch when there is
// none. Only a definite "no release" selects the branch: an outage or a rate
// limit must not turn a release install into a source build.
func (i *Installer) Latest(ctx context.Context, source Source) (Latest, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	var latest Latest
	if source.github != "" {
		var err error
		if latest.release, err = i.latestRelease(ctx, source.github); err != nil {
			return Latest{}, err
		}
	}
	refs := []string{"HEAD"}
	if latest.release != nil {
		latest.Version = latest.release.Tag
		// An annotated tag's peeled entry names the commit.
		refs = []string{"refs/tags/" + latest.Version, "refs/tags/" + latest.Version + "^{}"}
	}
	out, err := gitexec.Command(ctx, append([]string{"ls-remote", "--", source.URL}, refs...)...).Output()
	if err != nil {
		log.WithError(err).WithField("source", source.URL).Warn("plugin source lookup failed")
		return Latest{}, Error("Could not read the repository. Check the URL and this machine's git access to it.")
	}
	for line := range strings.Lines(string(out)) {
		commit, ref, _ := strings.Cut(strings.TrimSpace(line), "\t")
		// Git lists a tag before its peeled entry, so the commit wins.
		if commitID.MatchString(commit) && slices.Contains(refs, ref) {
			latest.Commit = commit
		}
	}
	if latest.Commit == "" {
		return Latest{}, Error("The repository has no commit to install.")
	}
	if latest.release == nil {
		latest.Version = latest.Commit[:12]
	}
	return latest, nil
}

func (i *Installer) latestRelease(ctx context.Context, repo string) (*release, error) {
	body, err := i.get(ctx, i.API+"/repos/"+repo+"/releases/latest")
	var status statusError
	if errors.As(err, &status) && status == http.StatusNotFound {
		return nil, nil
	}
	if errors.As(err, &status) && (status == http.StatusForbidden || status == http.StatusTooManyRequests) {
		return nil, Error("GitHub is limiting requests from this machine. Try again later.")
	}
	if err != nil {
		log.WithError(err).WithField("repository", repo).Warn("plugin release lookup failed")
		return nil, Error("Could not read the latest GitHub release. Try again later.")
	}
	defer body.Close()
	var r release
	if err := json.NewDecoder(io.LimitReader(body, maxResponse)).Decode(&r); err != nil || r.Tag == "" ||
		strings.ContainsAny(r.Tag, " \t\r\n*?[^~:\\") {
		return nil, Error("GitHub returned an unreadable release.")
	}
	return &r, nil
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("unexpected HTTP status %d", int(e)) }

func (i *Installer) get(ctx context.Context, address string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ocman")
	resp, err := i.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp.Body, nil
}
