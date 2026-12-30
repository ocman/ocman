package prworkflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

type createdLink struct {
	Remote string
	Number int
	Known  []*forge.PR
}

type linkList struct {
	PullRequests []Link `json:"pullRequests"`
	// An explicit owner RPC refresh reports successful fresh reads by row.
	// Older owners omit this field; their metadata still needs a hub lookup.
	FreshMetadata []bool `json:"freshMetadata,omitempty"`
}

func (m *Module) remote(t Target) (platforms.PullRequestWorkflow, error) {
	if m.d.Remote == nil {
		return nil, nil
	}
	return m.d.Remote(t)
}

func responseError(response platforms.PullRequestResponse, err error) error {
	if err != nil {
		return err
	}
	if response.Status < 200 || response.Status >= 300 {
		return fmt.Errorf("owner PR operation failed (%d): %s", response.Status, response.Body)
	}
	return nil
}

func (m *Module) forward(w http.ResponseWriter, r *http.Request, t Target, operation string) bool {
	owner, err := m.remote(t)
	if err == nil && owner == nil {
		return false
	}
	if err != nil {
		httpx.Unavailable(w, err, "PR workflow owner unavailable")
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(body) > 4096 || (len(body) > 0 && !json.Valid(body)) {
		http.Error(w, "Invalid PR request", http.StatusBadRequest)
		return true
	}
	if err := m.migrate(r.Context(), t, owner); err != nil {
		httpx.Fail(w, "transferring PR state to its owner", err, "Could not transfer PR state to its owner", http.StatusServiceUnavailable)
		return true
	}
	query := r.URL.Query()
	readMetadata := operation == "list" && !savedLinksRequested(query)
	refresh := refreshRequested(query)
	if readMetadata && !refresh {
		// Routine reads hydrate on the hub; explicit refresh also advances
		// watches on the owner and only falls back to the hub for metadata.
		query.Set("snapshot", "true")
	}
	response, err := owner.PullRequestOperation(r.Context(), platforms.PullRequestRequest{Operation: operation, SessionID: t.ownerSession(), Conversation: t.ownerConversation(), Query: query, Body: body})
	if err != nil {
		httpx.Unavailable(w, err, "PR workflow owner unavailable")
		return true
	}
	if operation == "change" && response.Status >= 200 && response.Status < 300 && m.d.Changed != nil {
		m.d.Changed(t.Platform, t.SessionID)
	}
	// Wire results use owner-local identity; REST callers keep the compound
	// platform and the public conversation ID they used to select this session.
	if response.Status == http.StatusOK {
		switch operation {
		case "list":
			var result linkList
			if json.Unmarshal(response.Body, &result) != nil || result.PullRequests == nil {
				http.Error(w, "Could not read linked PRs from the session owner", http.StatusBadGateway)
				return true
			}
			for i := range result.PullRequests {
				l := &result.PullRequests[i]
				l.Platform, l.SessionID, l.RemoteID = t.Platform, t.SessionID, t.RemoteID
				if l.LastError == legacyMetadataUnavailableMessage {
					// Older owners report a failed lookup as text; keep only the flag.
					l.LastError, l.MetadataUnavailable = "", true
				}
			}
			if readMetadata {
				ctx := forgehttp.WithFreshReads(prMetadataContext(r.Context(), query, refresh))
				m.refreshRemoteMetadata(ctx, result.PullRequests, result.FreshMetadata)
			}
			result.FreshMetadata = nil
			httpx.WriteJSON(w, result)
			return true
		case "change":
			var link Link
			if json.Unmarshal(response.Body, &link) == nil {
				link.Platform, link.SessionID, link.RemoteID = t.Platform, t.SessionID, t.RemoteID
				response.Body, _ = json.Marshal(link)
			}
		}
	}
	w.Header().Set("Content-Type", response.ContentType)
	w.WriteHeader(response.Status)
	_, _ = w.Write(response.Body)
	return true
}

// migrate transfers legacy hub-owned links before any new operation. The owner
// inserts only absent rows, so retrying after a lost acknowledgement cannot
// reset a watch or overwrite changes made directly on the owner. That also
// makes concurrent transfers safe, so it runs without m.mu: a slow owner must
// not hold up requests for others. The hub reads no forge and delivers nothing.
func (m *Module) migrate(ctx context.Context, t Target, owner platforms.PullRequestWorkflow) error {
	links, err := m.links(ctx, t.SessionID)
	if err != nil {
		return err
	}
	for _, l := range links {
		body, err := l.encode()
		if err != nil {
			return err
		}
		response, err := owner.PullRequestOperation(ctx, platforms.PullRequestRequest{Operation: "import", SessionID: t.ownerSession(), Conversation: t.ownerConversation(), Body: body})
		if err = responseError(response, err); err != nil {
			return err
		}
		// The owner's receipt keeps a retried import idempotent.
		if err := m.remove(ctx, l); err != nil && !errors.Is(err, errLinkGone) {
			return err
		}
	}
	return nil
}

// Operation serves authenticated owner-local RPCs through the same validation
// and feature handlers as REST and MCP. There is no caller-selected URL/method.
func (m *Module) Operation(ctx context.Context, platform string, req platforms.PullRequestRequest) platforms.PullRequestResponse {
	ctx = withOwnerCall(ctx, req.Conversation)
	recorder := httptest.NewRecorder()
	w := httpx.WithRequestLog(recorder)
	httpx.AddLogFields(w, log.Fields{"operation": req.Operation, "session_id": req.SessionID, "platform": platform})
	method := http.MethodGet
	if req.Operation == "change" || req.Operation == "feedback" || req.Operation == "unlink-all" {
		method = http.MethodPost
	}
	r := httptest.NewRequestWithContext(ctx, method, "/", bytes.NewReader(req.Body))
	q := maps.Clone(req.Query)
	if q == nil {
		q = make(map[string][]string)
	}
	q.Set("platform", platform)
	q.Del("remoteId")
	r.URL.RawQuery = q.Encode()
	r.SetPathValue("id", req.SessionID)
	switch req.Operation {
	case "sidebar-links":
		m.sidebarLinksOperation(w, r, platform)
	case "linked-sessions":
		m.linkedSessionsOperation(w, r, platform)
	case "counts":
		counts, err := m.BackgroundCounts(ctx)
		if err != nil {
			httpx.Fail(w, "reading PR watches", err, "Could not read PR watches", http.StatusInternalServerError)
			break
		}
		result := map[string]int{}
		for key, count := range counts {
			if key.Platform == platform {
				result[key.SessionID] = count
			}
		}
		httpx.WriteJSON(w, result)
	case "list":
		m.listLinks(w, r, true)
	case "change":
		m.change(w, r)
	case "unlink-all":
		m.unlinkAllOperation(w, r, platform)
	case "checks":
		m.checks(w, r)
	case "feedback":
		m.feedback(w, r)
	case "route":
		// Resolving the target records the route.
		if _, ok := m.target(w, r, req.SessionID); ok {
			w.WriteHeader(http.StatusNoContent)
		}
	case "created", "import":
		t, ok := m.target(w, r, req.SessionID)
		if !ok {
			break
		}
		if req.Operation == "created" {
			var input createdLink
			if json.Unmarshal(req.Body, &input) != nil || input.Number <= 0 || input.Remote == "" {
				http.Error(w, "Invalid PR link", http.StatusBadRequest)
			} else if err := m.LinkCreated(ctx, t, input.Remote, input.Number, input.Known...); err != nil {
				forgeFailed(w, "linking created PR", err, forge.RateLimit{}, "Could not link PR")
			}
		} else {
			m.importLink(w, r, t, req.Body)
		}
	default:
		http.Error(w, "Unknown PR operation", http.StatusBadRequest)
	}
	return recordedResponse(recorder)
}

func recordedResponse(w *httptest.ResponseRecorder) platforms.PullRequestResponse {
	return platforms.PullRequestResponse{Status: w.Code, ContentType: w.Header().Get("Content-Type"), Body: w.Body.Bytes()}
}

func (m *Module) importLink(w http.ResponseWriter, r *http.Request, t Target, body []byte) {
	var p persisted
	if json.Unmarshal(body, &p) != nil || p.Number <= 0 || p.Remote.Host == "" || p.Remote.Repo == "" {
		http.Error(w, "Invalid PR state", http.StatusBadRequest)
		return
	}
	l := p.link()
	l.Platform, l.SessionID, l.Directory, l.RemoteID = t.Platform, t.SessionID, t.Directory, t.RemoteID
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.d.DB == nil {
		http.Error(w, "PR storage unavailable", http.StatusServiceUnavailable)
		return
	}
	err := m.saveImport(r.Context(), l, body)
	if err != nil {
		httpx.Fail(w, "importing PR state", err, "Could not import PR state", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, map[string]bool{"imported": true})
}

func (m *Module) saveImport(ctx context.Context, l Link, original []byte) error {
	encoded, err := l.encode()
	if err != nil {
		return err
	}
	tx, err := m.d.DB.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Include the resolved local identity so a receipt cannot cross sessions.
	hash := sha256.Sum256(append([]byte(l.Platform+"\x00"+l.SessionID+"\x00"), original...))
	result, err := tx.ExecContext(ctx, `INSERT INTO pr_workflow_import VALUES(?) ON CONFLICT DO NOTHING`, hex.EncodeToString(hash[:]))
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if inserted > 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO session_pull_request VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number, string(encoded))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
