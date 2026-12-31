package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
)

func RunProviderCommand(args []string) bool { return providerCommand().Run(args) }

func providerCommand() acpexecution.Command {
	return acpexecution.Command{Agent: agent(), CLI: cliName}
}

// agent describes Kiro to the shared backend, which uses the user's own home.
func agent() acpbackend.Agent {
	return acpbackend.Agent{
		ID: ID, Name: platforms.DisplayName(ID), Catalog: newModelCatalog(""),
		Command: func(o acpbackend.Options) acpexec.Command { return launchCommand(o.CLI) },
		Env:     func(o acpbackend.Options) []string { return childEnv(o.Root) },
		Prepare: checkReady,
		Failure: failure,
		Replay:  &acpbackend.Replay{Origin: origin, Busy: heldElsewhere, ListedOnly: true},
	}
}

// launchCommand pins the V3 engine: V2 cannot list sessions and keeps its own
// store, and without the flag Kiro can choose either.
func launchCommand(cli string) acpexec.Command {
	return acpexec.Command{Executable: cli, Args: []string{"acp", "--agent-engine=v3"}}
}

// childEnv names a Kiro home other than the default explicitly, because the
// tmux server that hosts the supervisor can have an older environment than
// Ocman. The default is left unset, as for the user's own CLI.
func childEnv(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "KIRO_HOME=") })
	if home == "" || sameDirectory(home, standardHome()) {
		return env
	}
	return append(env, "KIRO_HOME="+home)
}

func sameDirectory(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

var errSignedOut = errors.New("not signed in to Kiro; run kiro-cli login on the machine running Ocman")

// checkReady explains why Kiro offers no sessions. Signed out, it answers the
// handshake but advertises nothing except how to sign in.
func checkReady(_ context.Context, c *acpexec.Client) error {
	info := c.Info()
	sessions := info.AgentCapabilities.SessionCapabilities
	switch {
	case info.AgentCapabilities.LoadSession && sessions.List != nil && sessions.Close != nil:
		return nil
	case !info.AgentCapabilities.LoadSession && len(info.AuthMethods) != 0:
		return errSignedOut
	}
	return errors.New("this Kiro CLI cannot list and close sessions; update kiro-cli on the machine running Ocman")
}

// errorType is the reason Kiro adds to the data of a refusal, or empty.
func errorType(err error) string {
	var rpc *acp.RequestError
	var data struct {
		ErrorType string `json:"errorType"`
	}
	if !errors.As(err, &rpc) || json.Unmarshal(rpc.Data, &data) != nil {
		return ""
	}
	return data.ErrorType
}

// heldElsewhere recognizes the refusal for a session open in another program.
// Kiro refuses the prompt, not the load.
func heldElsewhere(err error) bool { return errorType(err) == "SessionHeldElsewhereError" }

// origin reads the message ID and time Kiro reports in the _meta of an update.
// Only a prompt keeps its ID: Kiro stores the answers of one turn as several
// messages, which Ocman shows as one, live and stored alike.
func origin(p acp.SessionNotification) (string, int64) {
	var meta acp.Meta
	switch u := p.Update; {
	case u.UserMessageChunk != nil:
		meta = u.UserMessageChunk.Meta
	case u.AgentMessageChunk != nil:
		meta = u.AgentMessageChunk.Meta
	case u.AgentThoughtChunk != nil:
		meta = u.AgentThoughtChunk.Meta
	case u.ToolCall != nil:
		meta = u.ToolCall.Meta
	case u.ToolCallUpdate != nil:
		meta, _ = u.ToolCallUpdate.Meta.Value()
	}
	var kiro struct {
		MessageID string    `json:"messageId"`
		Timestamp time.Time `json:"timestamp"`
	}
	if json.Unmarshal(meta["kiro"], &kiro) != nil {
		return "", 0
	}
	if p.Update.UserMessageChunk == nil {
		kiro.MessageID = ""
	}
	return kiro.MessageID, max(kiro.Timestamp.UnixMilli(), 0)
}

// localSession leaves out cloud sessions, which do not run on this machine.
func localSession(info acp.SessionInfo) bool {
	var kiro struct {
		Source          string `json:"source"`
		ExecutionTarget struct {
			Kind string `json:"kind"`
		} `json:"executionTarget"`
	}
	if raw, ok := info.Meta["kiro"]; ok && json.Unmarshal(raw, &kiro) != nil {
		return false
	}
	return (kiro.Source == "" || kiro.Source == "local") && (kiro.ExecutionTarget.Kind == "" || kiro.ExecutionTarget.Kind == "local")
}
