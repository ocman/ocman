package provider

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func (a *Adapter) forwardNotice(w io.Writer, flush func(), id string, event providerprotocol.Event, headless bool) error {
	if a.draining || headless || w == io.Discard {
		return nil
	}
	var n providerprotocol.SessionNotice
	if json.Unmarshal(event.Properties, &n) != nil || n.SessionID == "" || (id != "" && id != n.SessionID) {
		return nil
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	if flush != nil {
		flush()
	}
	return nil
}
