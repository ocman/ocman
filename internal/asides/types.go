// Package asides answers side questions (/btw) about a conversation. A
// question runs in a temporary tool-free helper on the machine that owns the
// session; it never enters the main thread, its queue or its native transcript.
package asides

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/platforms"
)

type Status string

const (
	Answering Status = "answering"
	Answered  Status = "answered"
	Failed    Status = "failed"
)

// Exchange is one question and its answer. IDs count up within an aside.
type Exchange struct {
	ID         int    `json:"id"`
	Question   string `json:"question"`
	Answer     string `json:"answer,omitempty"`
	Status     Status `json:"status"`
	Error      string `json:"error,omitempty"`
	AskedAt    int64  `json:"askedAt"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

// Aside is a side conversation, numbered within its conversation.
type Aside struct {
	Number    int   `json:"number"`
	AskedAt   int64 `json:"askedAt"`
	Dismissed bool  `json:"dismissed,omitempty"`
	// SharedThrough is the last exchange the main agent was given, 0 for none.
	SharedThrough int        `json:"sharedThrough,omitempty"`
	Exchanges     []Exchange `json:"exchanges"`
}

// Reference is how a user names the aside, without the leading @.
func (a Aside) Reference() string { return fmt.Sprintf("btw-%d", a.Number) }

func (a Aside) latest() Exchange {
	if len(a.Exchanges) == 0 {
		return Exchange{}
	}
	return a.Exchanges[len(a.Exchanges)-1]
}

// Snapshot is the main conversation as the hub reads it, live output included.
type Snapshot struct {
	History   string `json:"history"` // quoted lines, already bounded
	Model     string `json:"model,omitempty"`
	Directory string `json:"directory,omitempty"`
}

type Operation string

const (
	List    Operation = "list"
	Ask     Operation = "ask"
	Reply   Operation = "reply"
	Retry   Operation = "retry"
	Stop    Operation = "stop"
	Dismiss Operation = "dismiss"
	Restore Operation = "restore"
	// Quote and Shared serve main-thread sends, never a browser.
	Quote  Operation = "quote"
	Shared Operation = "shared"
)

// asks reports the operations that start a helper and need a Snapshot.
func (o Operation) asks() bool { return o == Ask || o == Reply || o == Retry }

// Request is one operation on the owning machine. Root is the conversation's
// public ID, stable across platform switches; Binding is its current session.
type Request struct {
	Operation Operation `json:"operation"`
	Root      string    `json:"root"`
	Binding   string    `json:"binding"`
	Number    int       `json:"number,omitempty"`
	Question  string    `json:"question,omitempty"`
	Snapshot  Snapshot  `json:"snapshot,omitzero"`
	Numbers   []int     `json:"numbers,omitempty"` // Quote
	Shares    []Share   `json:"shares,omitempty"`  // Shared
}

// Result lists the conversation's asides after the operation.
type Result struct {
	Asides []Aside `json:"asides"`
	Number int     `json:"number,omitempty"` // the aside the operation touched
	// Refused explains a request that changed nothing, in the user's terms.
	Refused *Refusal `json:"refused,omitempty"`
	Quote   string   `json:"quote,omitempty"`
	Shares  []Share  `json:"shares,omitempty"`
}

// Refusal is an expected error with its HTTP status. It crosses the remote
// boundary inside Result.
type Refusal struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
	Waiting bool   `json:"waiting,omitempty"` // an answer under way will clear it
}

func (r *Refusal) Error() string { return r.Message }

func refuse(status int, format string, args ...any) error {
	return &Refusal{Status: status, Message: fmt.Sprintf(format, args...)}
}

var (
	errUnknown     = refuse(http.StatusNotFound, "That side question no longer exists.")
	errAnswering   = refuse(http.StatusConflict, "Wait for the current answer, or stop it first.")
	errUnsupported = refuse(http.StatusNotImplemented, "Side questions are not available on this platform.")
)

// Remote runs an operation on the machine that owns a remote session.
type Remote interface {
	Asides(context.Context, Request) (Result, error)
}

// Conversation is a resolved route: Root is public, Binding and Platform name
// the session that currently serves it.
type Conversation struct{ Root, Binding, Platform string }

func (c Conversation) remote() bool {
	owner, _ := platforms.SplitPlatformID(c.Platform)
	return owner != ""
}
