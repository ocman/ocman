package acpexec

import (
	acp "github.com/coder/acp-go-sdk"
)

// configOptions is the last list of config options an agent published for one
// session. changed is closed when a newer list replaces it.
type configOptions struct {
	list    []acp.SessionConfigOption
	changed chan struct{}
}

// ConfigOptions returns the options last published for a session this client
// created or loaded, and a channel that is closed at the next change. An agent
// can publish options after it opened the session, for example its models.
// The returned options must be treated as read-only.
func (c *Client) ConfigOptions(sessionID acp.SessionId) ([]acp.SessionConfigOption, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.options[sessionID]
	if o == nil {
		o = &configOptions{changed: make(chan struct{})}
		c.options[sessionID] = o
	}
	return o.list, o.changed
}

func (c *Client) setConfigOptions(sessionID acp.SessionId, list []acp.SessionConfigOption) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if o := c.options[sessionID]; o != nil {
		close(o.changed)
	}
	c.options[sessionID] = &configOptions{list: list, changed: make(chan struct{})}
}

// openedConfigOptions records the options in the answer that opened a session,
// unless an update that followed the answer was handled first.
func (c *Client) openedConfigOptions(sessionID acp.SessionId, list []acp.SessionConfigOption) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.options[sessionID] == nil {
		c.options[sessionID] = &configOptions{list: list, changed: make(chan struct{})}
	}
}

func (c *Client) forgetConfigOptions(sessionID acp.SessionId) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.options, sessionID)
}
