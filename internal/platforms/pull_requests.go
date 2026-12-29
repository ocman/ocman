package platforms

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"github.com/ocman/ocman/internal/forge"
)

// PullRequestRequest is a closed feature operation, never an HTTP proxy.
// Platform and ownership are supplied by the resolved adapter, not the payload.
type PullRequestRequest struct {
	Operation string `json:"operation"`
	SessionID string `json:"sessionId"`
	// Conversation is the hub conversation that keys the links when SessionID
	// is one of its executions. Empty means SessionID is the conversation.
	Conversation string          `json:"conversation,omitempty"`
	Query        url.Values      `json:"query,omitempty"`
	Body         json.RawMessage `json:"body,omitempty"`
}

type PullRequestResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Body        []byte `json:"body"`
}

// PullRequestWorkflow routes application PR state to the session owner.
type PullRequestWorkflow interface {
	PullRequestOperation(context.Context, PullRequestRequest) (PullRequestResponse, error)
}

// PullRequestSidebarLink is display-only owner state. Watch checkpoints and
// pending messages never leave the owner in the sidebar snapshot.
type PullRequestSidebarLink struct {
	SessionID string       `json:"sessionId"`
	Directory string       `json:"directory"`
	Remote    forge.Remote `json:"remote"`
	Number    int          `json:"number"`
	PR        forge.PR     `json:"pr"`
	Watching  bool         `json:"watching"`
	LastError string       `json:"lastError,omitempty"`
	// Title is empty from older owners, and for merged and closed PRs linked
	// to a single session.
	Title string `json:"title,omitempty"`
	// SessionCreatedAt is zero when unknown and from older owners.
	SessionCreatedAt time.Time `json:"sessionCreatedAt,omitzero"`
}

type PullRequestSidebarStatus string

const (
	PRSidebarUnavailable PullRequestSidebarStatus = ""
	PRSidebarPending     PullRequestSidebarStatus = "pending"
	PRSidebarUnsupported PullRequestSidebarStatus = "unsupported"
	PRSidebarReady       PullRequestSidebarStatus = "ready"
)

// PullRequestSidebarReader reads the last synced snapshot without owner I/O.
type PullRequestSidebarReader interface {
	PullRequestSidebar() ([]PullRequestSidebarLink, PullRequestSidebarStatus)
}
