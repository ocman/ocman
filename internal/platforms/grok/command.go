package grok

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
)

func RunProviderCommand(args []string) bool { return providerCommand().Run(args) }

func providerCommand() acpexecution.Command {
	return acpexecution.Command{Agent: agent(), CLI: "grok"}
}

// agent describes Grok to the shared backend, which uses the user's own home.
func agent() acpbackend.Agent {
	return acpbackend.Agent{
		ID: ID, Name: platforms.DisplayName(ID), Catalog: newModelCatalog(""),
		Command: func(o acpbackend.Options) acpexec.Command { return launchCommand(o.CLI) },
		Env:     func(o acpbackend.Options) []string { return childEnv(o.Root) },
		Prepare: signIn,
		Failure: failure,
		Replay:  &acpbackend.Replay{Origin: origin, Busy: heldElsewhere, Missing: notFound},
	}
}

func launchCommand(cli string) acpexec.Command {
	return acpexec.Command{Executable: cli, Args: []string{"--no-auto-update", "agent", "--no-leader", "stdio"}}
}

// childEnv names the Grok home explicitly, because the tmux server that hosts
// the supervisor can have an older environment than Ocman. Nothing else is
// overridden, so the user's own settings apply.
func childEnv(home string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GROK_HOME=") })
	return append(env, "GROK_HOME="+home)
}

// signIn selects the user's saved login, or their API key. Grok lists sessions
// without it but refuses to load them.
func signIn(ctx context.Context, c *acpexec.Client) error {
	for _, method := range []acp.AuthMethodId{"cached_token", "xai.api_key"} {
		_, err := c.Authenticate(ctx, acp.AuthenticateRequest{MethodId: method, Meta: acp.Meta{"headless": json.RawMessage("true")}})
		if !errors.Is(err, platforms.ErrUnsupported) {
			return err
		}
	}
	return errors.New("not signed in to Grok; run grok login on the machine running Ocman")
}

// heldElsewhere recognizes the refusal for a session open in another Grok.
func heldElsewhere(err error) bool { return errorCode(err) == "held_by_other_process" }

// notFound recognizes the refusal to load a session the user deleted.
func notFound(err error) bool { return errorCode(err) == "FS_NOT_FOUND" }

// errorCode is the code Grok adds to the data of a refusal, or empty.
func errorCode(err error) string {
	var rpc *acp.RequestError
	var data struct {
		Code string `json:"code"`
	}
	if !errors.As(err, &rpc) || json.Unmarshal(rpc.Data, &data) != nil {
		return ""
	}
	return data.Code
}

// origin reads the message ID and time Grok reports in _meta.
func origin(p acp.SessionNotification) (string, int64) {
	id := ""
	if u := p.Update.UserMessageChunk; u != nil {
		_ = json.Unmarshal(u.Meta["messageId"], &id)
	}
	at := int64(0)
	_ = json.Unmarshal(p.Meta["agentTimestampMs"], &at)
	return id, max(at, 0)
}
