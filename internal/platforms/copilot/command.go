package copilot

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
)

// JSON-RPC codes Copilot refuses with.
const (
	codeAuthRequired    = -32000
	codeSessionNotFound = -32002
)

func RunProviderCommand(args []string) bool { return providerCommand().Run(args) }

func providerCommand() acpexecution.Command {
	return acpexecution.Command{Agent: agent(), CLI: "copilot"}
}

// agent describes Copilot to the shared backend, which uses the user's own home.
func agent() acpbackend.Agent {
	return acpbackend.Agent{
		ID: ID, Name: platforms.DisplayName(ID), Catalog: newModelCatalog(""),
		Command:   func(o acpbackend.Options) acpexec.Command { return launchCommand(o.CLI) },
		Env:       func(o acpbackend.Options) []string { return childEnv(o.Root) },
		Prepare:   checkVersion,
		Failure:   failure,
		Configure: configure,
		Replay: &acpbackend.Replay{
			Missing: func(err error) bool { return errorCode(err) == codeSessionNotFound },
			Check:   checkOpen,
			Recheck: recheckOpen,
			Busy:    openElsewhere,
			Read:    readStored,
			Unsaved: true,
			Update:  liveUpdate,
		},
	}
}

// checkVersion refuses a process that is older than the connection check allows,
// because the CLI can change after that check.
func checkVersion(_ context.Context, c *acpexec.Client) error {
	name := ""
	if info := c.Info().AgentInfo; info != nil {
		name = info.Version
	}
	if version := versionPattern.FindStringSubmatch(name); version == nil || !atLeast(version[1:], minVersion) {
		return fmt.Errorf("copilot %s is too old. Ocman needs 1.0.81 or newer. Run copilot update", cmp.Or(name, "of an unknown version"))
	}
	return nil
}

// launchCommand disables the CLI's own updates, so the version Ocman checked is
// the one that runs.
func launchCommand(cli string) acpexec.Command {
	return acpexec.Command{Executable: cli, Args: []string{"--acp", "--no-auto-update"}}
}

// childEnv names the Copilot home explicitly, because the tmux server that hosts
// the supervisor can have an older environment than Ocman. Nothing else is
// overridden, so the user's own settings apply.
func childEnv(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "COPILOT_HOME=") })
	return append(env, "COPILOT_HOME="+home)
}

func errorCode(err error) int {
	var rpc *acp.RequestError
	if !errors.As(err, &rpc) {
		return 0
	}
	return rpc.Code
}

// failure tells the user why Copilot refused a prompt. A refusal can quote the
// prompt, so only its code is passed on. Most failed turns are no refusal: they
// end as if they finished and leave the reason in the record.
func failure(err error) string {
	switch code := errorCode(err); code {
	case 0:
		return "GitHub Copilot could not finish this turn."
	case codeAuthRequired:
		return errSignedOut.Error()
	default:
		return fmt.Sprintf("GitHub Copilot could not finish this turn (error %d).", code)
	}
}

var errSignedOut = errors.New("not signed in to GitHub Copilot; run copilot login on the machine running Ocman")

// liveUpdate makes a live update match the record: a turn is one message, and
// what a subagent does is not part of the conversation.
func liveUpdate(p acp.SessionNotification) (acp.SessionUpdate, bool) {
	u := p.Update
	switch {
	case u.AgentMessageChunk != nil:
		chunk := *u.AgentMessageChunk
		chunk.MessageId, u.AgentMessageChunk = nil, &chunk
		return u, !fromSubagent(chunk.Meta)
	case u.AgentThoughtChunk != nil:
		chunk := *u.AgentThoughtChunk
		chunk.MessageId, u.AgentThoughtChunk = nil, &chunk
		return u, !fromSubagent(chunk.Meta)
	case u.ToolCall != nil:
		call := *u.ToolCall
		if name, ok := strings.CutPrefix(call.Title, "ocman-"); ok && call.Kind == acp.ToolKindOther {
			call.Kind = acp.ToolKind("ocman_" + name)
		}
		if bytes.Contains(call.RawInput, []byte(`"file_text"`)) {
			call.Kind = toolKind("create")
		}
		call.RawInput = toolInput(call.RawInput)
		u.ToolCall = &call
		return u, !fromSubagent(call.Meta)
	case u.ToolCallUpdate != nil:
		meta, _ := u.ToolCallUpdate.Meta.Value()
		return u, !fromSubagent(meta)
	}
	return u, true
}

func fromSubagent(meta acp.Meta) bool {
	var data struct {
		AgentID string `json:"agentId"`
	}
	return json.Unmarshal(meta["github.com/copilot"], &data) == nil && data.AgentID != ""
}
