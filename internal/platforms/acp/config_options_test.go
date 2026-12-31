package acpexec

import (
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

func option(id string) []acp.SessionConfigOption {
	return []acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{Id: acp.SessionConfigId(id)}}}
}

func optionID(t *testing.T, c *Client, session acp.SessionId) string {
	t.Helper()
	list, _ := c.ConfigOptions(session)
	if len(list) == 0 {
		return ""
	}
	return string(list[0].Select.Id)
}

func TestConfigOptionsFollowUpdates(t *testing.T) {
	c := &Client{options: map[acp.SessionId]*configOptions{}}
	c.openedConfigOptions("s", option("opened"))
	if got := optionID(t, c, "s"); got != "opened" {
		t.Fatalf("after opening = %q", got)
	}
	_, changed := c.ConfigOptions("s")
	c.setConfigOptions("s", option("updated"))
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("the change was not signalled")
	}
	// The answer that opened a session can be handled after a later update.
	c.openedConfigOptions("s", option("opened"))
	if got := optionID(t, c, "s"); got != "updated" {
		t.Fatalf("an older answer replaced the update: %q", got)
	}
	if got := optionID(t, c, "other"); got != "" {
		t.Fatalf("another session has %q", got)
	}
	c.forgetConfigOptions("s")
	if got := optionID(t, c, "s"); got != "" {
		t.Fatalf("a closed session kept %q", got)
	}
}

// An update can arrive while the answer that opened the session is recorded.
func TestOpeningNeverReplacesAConcurrentUpdate(t *testing.T) {
	opened, updated := option("opened"), option("updated")
	for range 50000 {
		c := &Client{options: map[acp.SessionId]*configOptions{}}
		var work sync.WaitGroup
		work.Go(func() { c.openedConfigOptions("s", opened) })
		work.Go(func() { c.setConfigOptions("s", updated) })
		work.Wait()
		if got := optionID(t, c, "s"); got != "updated" {
			t.Fatalf("the answer replaced the update: %q", got)
		}
	}
}

func TestClientRecordsConfigOptionUpdates(t *testing.T) {
	c := startTestClient(t, "normal", Handlers{})
	if err := c.conn.callbacks.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: acp.SessionUpdate{
		ConfigOptionUpdate: &acp.SessionConfigOptionUpdate{ConfigOptions: option("model")}}}); err != nil {
		t.Fatal(err)
	}
	if got := optionID(t, c, "s"); got != "model" {
		t.Fatalf("recorded %q", got)
	}
}
