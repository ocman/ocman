package acpexec

import (
	"context"
	"flag"
	"net/netip"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/promptsuggest"
)

// MCPConfig is passed only to managed execution clients. History readers
// use the zero value and never receive the owner's credentials.
type MCPConfig struct {
	Platform     string
	MCPAddr      string
	MCPTokenFile string
	// PromptSuggestionsFile is the owner's published suggested-prompts setting.
	// It does not depend on the MCP listener. Empty means off.
	PromptSuggestionsFile string
}

// OwnerArgs are the supervisor flags BindFlags reads. The MCP flags are left
// out while the owner has no MCP listener.
func OwnerArgs(addr, dataDir string) []string {
	args := []string{"--prompt-suggestions-file", promptsuggest.Path(dataDir)}
	if addr == "" {
		return args
	}
	return append(args, "--mcp-addr", addr, "--mcp-token-file", mcpauth.TokenPath(dataDir))
}

func (m *MCPConfig) BindFlags(fs *flag.FlagSet, platform string) {
	m.Platform = platform
	fs.StringVar(&m.MCPAddr, "mcp-addr", "", "bound Ocman MCP listener address")
	fs.StringVar(&m.MCPTokenFile, "mcp-token-file", "", "file holding the MCP listener's bearer token")
	fs.StringVar(&m.PromptSuggestionsFile, "prompt-suggestions-file", "", "file holding the owner's suggested prompts setting")
}

func (m MCPConfig) Servers(id string) []acp.McpServer {
	addr, err := netip.ParseAddrPort(m.MCPAddr)
	if err != nil || !addr.Addr().IsLoopback() || m.Platform == "" {
		return []acp.McpServer{}
	}
	headers := []acp.HttpHeader{}
	if token := mcpauth.ReadToken(m.MCPTokenFile); token != "" {
		for name, value := range mcpauth.SessionHeaders(token, m.Platform, id) {
			headers = append(headers, acp.HttpHeader{Name: name, Value: value})
		}
	}
	return []acp.McpServer{{Http: &acp.McpServerHttpInline{Name: "ocman", Url: "http://" + m.MCPAddr + "/mcp", Headers: headers}}}
}

// CreateSession uses the draft ID because the native ID does not exist yet.
func (c *Client) CreateSession(ctx context.Context, dir string, creation *platforms.CreationIdentity) (acp.NewSessionResponse, error) {
	var id string
	if creation != nil {
		id = creation.SessionID
	}
	return c.NewSession(ctx, acp.NewSessionRequest{Cwd: dir, McpServers: c.mcp.Servers(id)})
}
