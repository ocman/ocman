package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// Target names the conversation whose links are read or changed. SessionID is
// its Ocman ID, which alone keys its links. Platform is where it is active
// now. Execution, when set, is its active execution: a remote owner resolves
// the session by it and keys the links by the conversation it is sent with.
type Target struct {
	Platform, SessionID, Directory, RemoteID string
	Execution                                string
}

// ownerSession is the session ID a remote owner resolves for t.
func (t Target) ownerSession() string {
	if t.Execution != "" {
		return t.Execution
	}
	return t.SessionID
}

// ownerConversation is the conversation sent with ownerSession, or "" when
// they are the same.
func (t Target) ownerConversation() string {
	if t.Execution != "" && t.Execution != t.SessionID {
		return t.SessionID
	}
	return ""
}

type Deps struct {
	// ProjectHandler serves only the project PR routes exposed to MCP.
	ProjectHandler http.Handler
	// FindSessions returns all exact-directory candidates in the requested scope.
	// An unavailable owner or incomplete read must return an error, not partial results.
	FindSessions func(context.Context, string, string, string) ([]Target, error)
	// Caller resolves the local session that an MCP request's caller context
	// names by platform kind and native ID.
	Caller func(ctx context.Context, kind, nativeID string) (Target, error)
	// Output reads the recent output of a local session and its native
	// subagents. A subagent's own output belongs to its root session.
	Output       func(ctx context.Context, platform, id string) (Output, error)
	DB           *state.DB
	Target       func(http.ResponseWriter, *http.Request, string) (Target, bool)
	Owner        func(context.Context, Target) (hostsvc.Host, error)
	ResolveForge func(forge.Remote) (forge.Forge, bool)
	// Enqueue is the shared session queue, never a platform-specific send.
	Enqueue func(context.Context, string, platforms.SendMessageRequest) error
	Ready   func(context.Context, Target) bool
	Now     func() time.Time
	// Remote resolves only remote session owners. Local targets return nil.
	Remote       func(Target) (platforms.PullRequestWorkflow, error)
	SidebarLinks func(platform string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus)
	// Machines lists the enabled remote owners for the overview.
	Machines func(context.Context) ([]Machine, error)
	// SessionTitle names a session owned by this instance, or returns "".
	SessionTitle func(ctx context.Context, platform, id string) string
	// SessionsCreated reads when local conversations started, by Ocman ID. A
	// platform switch does not change it. Unknown sessions are left out.
	SessionsCreated func(ctx context.Context, ids []string) (map[string]time.Time, error)
	// Conversation maps a local platform and session ID to the platform the
	// conversation is active on and its Ocman ID, which keys its links,
	// without opening the session. Nil leaves the pair unchanged.
	Conversation func(ctx context.Context, platform, id string) (string, string, error)
	// Platform names the platform a conversation is active on, given only its
	// Ocman ID, or "" when no connection serves it. A disconnected machine's
	// session still names that machine. It must not open the session.
	Platform func(ctx context.Context, conversation string) (string, error)
	// Platforms is Platform for many conversations at once. Those Platform
	// answers "" for may be left out. Nil asks Platform for each.
	Platforms   func(ctx context.Context, conversations []string) (map[string]string, error)
	AdmitChange func(context.Context, string) (func(), error)
	// Execution names the active execution a remote owner resolves a switched
	// conversation by, or "" when it has not switched. Nil means unswitched.
	Execution func(context.Context, Target) (string, error)
	// Changed publishes an invalidation after a successful durable mutation.
	// It must not acquire the module mutex, which may still be held.
	Changed func(platform, sessionID string)
	// MetadataUpdated publishes links whose slow forge lookup finished after
	// their request answered with stale data.
	MetadataUpdated func([]Link)
}
type Module struct {
	d Deps
	// mu serializes changes to stored links with watch delivery, and guards
	// paused. Never hold it across forge or remote owner calls: a slow one
	// would block every other PR request, and waiting ignores cancellation.
	mu     sync.Mutex
	paused map[string]time.Time
	// starts holds the watch starts still reading the forge, so an unwatch or
	// unlink can stop them even though the link is not watched yet.
	starts  map[*watchStart]struct{}
	sidebar *sidebarLookups
	// statusRetry delays PRs whose background status read failed. Only the
	// status refresh worker uses it.
	statusRetry map[string]statusRetry
	// observed is the last observationTime, in Unix milliseconds.
	observed      atomic.Int64
	overviewState *overviewState
	// created runs the scans for PRs that ended turns created. createdMu
	// serializes them and guards notCreated, the PRs the forge ruled out.
	created    module.Workers
	createdMu  sync.Mutex
	notCreated map[createdPR]struct{}
	// createdRetry spaces the rereads of a turn that is not stored yet.
	createdRetry []time.Duration
	// turnEnds holds when each session's latest idle event arrived.
	turnEnds sync.Map
}

func New(d Deps) *Module {
	return &Module{d: d, paused: make(map[string]time.Time), starts: make(map[*watchStart]struct{}), sidebar: newSidebarLookups(), statusRetry: make(map[string]statusRetry), overviewState: newOverviewState(), notCreated: make(map[createdPR]struct{}), createdRetry: []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}}
}

type watchStart struct {
	link    Link
	stopped bool
}

// stopStarts marks l's watch starts as stopped. Caller holds m.mu.
func (m *Module) stopStarts(l Link) {
	for s := range m.starts {
		if s.link.SessionID == l.SessionID && s.link.Remote.Host == l.Remote.Host && s.link.Remote.Repo == l.Remote.Repo && s.link.Number == l.Number {
			s.stopped = true
		}
	}
}

func (*Module) Name() string { return "pr-workflow" }
func (m *Module) Routes(r module.Router) {
	r.Local("GET /api/pull-requests", m.overview)
	r.Local("POST /api/pull-requests/unlink", m.unlinkAll)
	// Counts only, so it is as open as the other analytics.
	r.Handle("GET /api/analytics/pull-requests", m.stats)
	r.Local("GET /api/session/{id}/pull-requests", m.list)
	r.Local("GET /api/session/{id}/pull-request-checks", m.checks)
	r.Local("POST /api/session/{id}/pull-requests", m.change)
	r.Local("POST /api/session/{id}/pull-request-feedback", m.feedback)
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) {
	m.listLinks(w, r, false)
}

func (m *Module) listLinks(w http.ResponseWriter, r *http.Request, ownerRPC bool) {
	if t, remote := remoteSidebarTarget(r); remote {
		m.listRemoteSidebar(w, r, t)
		return
	}
	q := r.URL.Query()
	if m.localSnapshot(w, r) {
		return
	}
	t, ok := m.target(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if m.forward(w, r, t, "list") {
		return
	}
	// Passive reads use durable state without contacting a forge.
	if savedLinksRequested(q) {
		m.writeSavedLinks(w, r, t)
		return
	}
	refresh := refreshRequested(q)
	links, err := m.targetLinks(r.Context(), t, false)
	if err != nil {
		httpx.Fail(w, "loading linked PRs", err, "Could not load linked PRs", http.StatusInternalServerError)
		return
	}
	// Filter before forge reads so one PR costs one lookup.
	links = filterLinks(links, q)
	if q.Get("sidebar") == "1" && !refresh {
		links = limitSidebarMetadata(links, q)
	}
	metadataCtx := prMetadataContext(r.Context(), q, refresh)
	result := linkList{PullRequests: links}
	if q.Get("sidebar") == "1" && !refresh {
		m.sidebarMetadata(r.Context(), q, links)
		httpx.WriteJSON(w, result)
		return
	}
	if refresh && q.Get("sidebar") != "1" {
		metadataCtx = forgehttp.WithFreshReads(metadataCtx)
		if ownerRPC && len(links) > 0 {
			result.FreshMetadata = make([]bool, len(links))
		}
	}
	for i := range links {
		if refresh && links[i].Watching {
			// The watch must be compared with its state from before this read.
			if stored, err := m.storedLink(r.Context(), links[i]); err == nil {
				stored.Platform = links[i].Platform
				links[i] = stored
			}
		}
		ctx, cancel := context.WithTimeout(metadataCtx, 10*time.Second)
		pr, err := m.lookupPRMetadata(ctx, links[i], true)
		cancel()
		if err == nil {
			links[i].applyMetadata(pr)
			if result.FreshMetadata != nil {
				result.FreshMetadata[i] = true
			}
			if refresh && links[i].Watching {
				m.processLinks(r.Context(), links[i:i+1], true)
			}
		} else if !errors.Is(err, errMetadataForgeUnavailable) || refresh || q.Get("sidebar") == "1" {
			links[i].markMetadataUnavailable()
		}
	}
	httpx.WriteJSON(w, result)
}

// filterLinks narrows links by the optional number, host and repo query values.
func filterLinks(links []Link, q url.Values) []Link {
	number, _ := strconv.Atoi(q.Get("number"))
	host, repo := q.Get("host"), q.Get("repo")
	if number <= 0 && host == "" && repo == "" {
		return links
	}
	out := make([]Link, 0, len(links))
	for _, l := range links {
		if (number <= 0 || l.Number == number) && (host == "" || l.Remote.Host == host) && (repo == "" || l.Remote.Repo == repo) {
			out = append(out, l)
		}
	}
	return out
}

type changeRequest struct {
	Remote  string `json:"remote"`
	Number  int    `json:"number"`
	Action  string `json:"action"`
	Host    string `json:"host"`
	Repo    string `json:"repo"`
	HeadSHA string `json:"headSha"`
}

func (m *Module) change(w http.ResponseWriter, r *http.Request) {
	if m.d.AdmitChange != nil {
		release, err := m.d.AdmitChange(r.Context(), r.PathValue("id"))
		if err != nil {
			http.Error(w, "Conversation is changing. Retry the PR update.", http.StatusConflict)
			return
		}
		defer release()
	}
	t, ok := m.target(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if m.forward(w, r, t, "change") {
		return
	}
	var req changeRequest
	if !httpx.ReadJSON(w, r, 4096, &req) {
		return
	}
	// The remote and repository are the caller's text until they are resolved.
	httpx.AddLogFields(w, log.Fields{"number": req.Number})
	if slices.Contains([]string{"link", "unlink", "watch", "unwatch", "merge"}, req.Action) {
		httpx.AddLogFields(w, log.Fields{"action": req.Action})
	}
	if req.Number <= 0 {
		http.Error(w, "A positive PR number is required", http.StatusBadRequest)
		return
	}
	if req.Action == "link" && (req.Host != "" || req.Repo != "") {
		if _, err := explicitRemote(req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if m.d.DB == nil {
		http.Error(w, "PR storage unavailable", http.StatusServiceUnavailable)
		return
	}
	switch req.Action {
	case "watch":
		m.watch(w, r, t, req)
		return
	case "merge":
		if l, ok := m.requestedLink(w, r, t, req); ok {
			m.merge(w, r, l, req.HeadSHA)
		}
		return
	}
	var l Link
	if req.Action == "link" {
		var err error
		if req.Host != "" || req.Repo != "" {
			l, err = m.externalLink(r.Context(), t, req)
		} else {
			l, err = m.newLink(r.Context(), t, req.Remote, req.Number)
		}
		logPR(w, l.Remote, req.Number)
		if err != nil {
			forgeFailed(w, "linking PR", err, forge.RateLimit{}, "Could not link PR. Check its number, repository, forge configuration and owner connection.")
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		// Linking twice must not reset an existing watch.
		links, err := m.targetLinks(r.Context(), t, true)
		if err != nil {
			httpx.Fail(w, "reading linked PRs", err, "PR storage unavailable", http.StatusInternalServerError)
			return
		}
		for _, existing := range links {
			if existing.Remote.Host == l.Remote.Host && existing.Remote.Repo == l.Remote.Repo && existing.Number == l.Number {
				httpx.WriteJSON(w, existing)
				return
			}
		}
	} else {
		m.mu.Lock()
		defer m.mu.Unlock()
		var ok bool
		if l, ok = m.requestedLink(w, r, t, req); !ok {
			return
		}
		switch req.Action {
		case "unlink":
			if err := m.unlink(r.Context(), l); errors.Is(err, errLinkGone) {
				http.Error(w, "Linked PR changed during the unlink. Retry the unlink.", http.StatusConflict)
				return
			} else if err != nil {
				httpx.Fail(w, "unlinking PR", err, "Could not unlink PR", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case "unwatch":
			m.stopStarts(l)
			l.Watching = false
			l.Pending = ""
			l.LastError = ""
		default:
			http.Error(w, "Unknown PR action", http.StatusBadRequest)
			return
		}
	}
	save := m.update
	if req.Action == "link" {
		l.PR = m.confirmedMerge(r.Context(), l)
		save = m.put
	}
	writeSaved(w, l, save(r.Context(), l))
}

// requestedLink loads t's link that req names, or answers the request.
func (m *Module) requestedLink(w http.ResponseWriter, r *http.Request, t Target, req changeRequest) (Link, bool) {
	links, err := m.targetLinks(r.Context(), t, true)
	if err != nil {
		httpx.Fail(w, "reading linked PRs", err, "PR storage unavailable", http.StatusInternalServerError)
		return Link{}, false
	}
	for _, l := range links {
		if l.Remote.Host == req.Host && l.Remote.Repo == req.Repo && l.Number == req.Number {
			logPR(w, l.Remote, l.Number)
			return l, true
		}
	}
	http.Error(w, "Linked PR not found", http.StatusNotFound)
	return Link{}, false
}

// watch reads the PR's starting state without m.mu, then applies it to the
// link as it is stored by then.
func (m *Module) watch(w http.ResponseWriter, r *http.Request, t Target, req changeRequest) {
	l, ok := m.requestedLink(w, r, t, req)
	if !ok {
		return
	}
	if l.Watching {
		httpx.WriteJSON(w, l)
		return
	}
	if err := m.checkOwner(r.Context(), l); err != nil {
		httpx.Unavailable(w, err, "Session owner unavailable")
		return
	}
	start := &watchStart{link: l}
	m.mu.Lock()
	m.starts[start] = struct{}{}
	m.mu.Unlock()
	snapshot, pr, err := m.read(r.Context(), l)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.starts, start)
	if err != nil {
		forgeFailed(w, "reading PR checks and feedback", err, forge.RateLimit{}, "Could not read PR checks and feedback")
		return
	}
	if l, ok = m.requestedLink(w, r, t, req); !ok {
		return
	}
	if start.stopped {
		http.Error(w, "Watching was stopped before it started", http.StatusConflict)
		return
	}
	if l.Watching {
		httpx.WriteJSON(w, l)
		return
	}
	// A merge confirmed meanwhile outranks the earlier read.
	if (pr.Status != "open" && pr.Status != "draft") || l.PR.Status == "merged" {
		http.Error(w, "Only open PRs can be watched", http.StatusConflict)
		return
	}
	l.Snapshot, l.PR, l.Watching, l.Failures, l.CommentWakes, l.NextAt, l.LastError = snapshot, pr, true, 0, 0, 0, ""
	writeSaved(w, l, m.update(r.Context(), l))
}

func writeSaved(w http.ResponseWriter, l Link, err error) {
	if errors.Is(err, errLinkGone) {
		http.Error(w, "Linked PR not found", http.StatusNotFound)
		return
	} else if err != nil {
		httpx.Fail(w, "saving linked PR", err, "Could not save linked PR", http.StatusInternalServerError)
		return
	}
	l.BackgroundTask = l.hasBackgroundTask()
	httpx.WriteJSON(w, l)
}

// newLink reads the PR to link. A failure still returns the remote it resolved.
func (m *Module) newLink(ctx context.Context, t Target, remote string, number int, known ...*forge.PR) (Link, error) {
	if m.d.Owner == nil {
		return Link{}, errNoOwner
	}
	h, err := m.d.Owner(ctx, t)
	if err != nil {
		return Link{}, err
	}
	upstreams, err := h.ProjectUpstreams(ctx, t.Directory)
	if err != nil {
		return Link{}, err
	}
	for _, rem := range upstreams.Remotes {
		if rem.Name != remote {
			continue
		}
		f, ok := m.d.ResolveForge(rem)
		if !ok {
			return Link{Remote: rem}, errForgeUnavailable
		}
		var pr forge.PR
		if len(known) > 0 && known[0] != nil {
			pr = *known[0]
		} else {
			pr, err = f.LookupPR(ctx, rem.Repo, number)
			if err != nil {
				return Link{Remote: rem}, err
			}
		}
		return Link{Platform: t.Platform, SessionID: t.SessionID, Directory: t.Directory, RemoteID: t.RemoteID, Remote: rem, Number: number, PR: pr}, nil
	}
	return Link{}, errUpstreamNotFound
}

// LinkCreated is called after an explicit PR launch. Errors never undo the launch.
func (m *Module) LinkCreated(ctx context.Context, t Target, remote string, number int, known ...*forge.PR) error {
	if owner, err := m.remote(t); err != nil {
		return err
	} else if owner != nil {
		if err := m.migrate(ctx, t, owner); err != nil {
			return err
		}
		body, err := json.Marshal(createdLink{Remote: remote, Number: number, Known: known})
		if err != nil {
			return err
		}
		response, err := owner.PullRequestOperation(ctx, platforms.PullRequestRequest{Operation: "created", SessionID: t.ownerSession(), Conversation: t.ownerConversation(), Body: body})
		return responseError(response, err)
	}
	l, err := m.newLink(ctx, t, remote, number, known...)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l.PR = m.confirmedMerge(ctx, l)
	return m.put(ctx, l)
}

func (m *Module) checkOwner(ctx context.Context, l Link) error {
	if m.d.Owner == nil {
		return errNoOwner
	}
	_, err := m.d.Owner(ctx, targetOf(l))
	return err
}

func bounded(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\x00", ""))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func (m *Module) Run(ctx context.Context) {
	// Sidebar lookups that outlive their request run under the module lifetime.
	m.sidebar.workers.Bind(ctx)
	defer m.sidebar.workers.Close()
	m.created.Bind(ctx)
	defer m.created.Close()
	if m.d.DB == nil {
		<-ctx.Done()
		return
	}
	// Separate from the watch sweep, so a backlog never delays a notice.
	var status sync.WaitGroup
	defer status.Wait()
	status.Go(func() { module.Every(ctx, "pr-status", statusRefreshInterval, m.refreshSaved) })
	module.Every(ctx, "pr-watch", 2*time.Minute, func(ctx context.Context) { m.sweep(ctx) })
}
