package webhook

import (
	"context"
	"net/http"

	"filippo.io/age"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

// rotateInbox rotates an inbox key. The relay persists a new recipient
// before it replies, so a rotate request that dies after that commit is
// ambiguous, not a refusal, and the generated private key must not die
// with it: deliveries land encrypted to the recipient the relay took.
//
// A generated identity is therefore staged in state.db before the call
// and stays staged until the relay positively shows it applied (the
// rotate reply, or a management view naming its recipient). A management
// read is only a snapshot and can never prove a rotation failed, so a
// stage is never discarded; an unconfirmed stage is reused by the next
// reset instead of being replaced by a fresh key.
func (m *Module) rotateInbox(w http.ResponseWriter, r *http.Request, inbox state.WebhookInbox) {
	var req struct {
		Recipient string `json:"recipient"`
		Reset     bool   `json:"reset"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	if req.Reset {
		req.Recipient = ""
	}
	// Serialize rotations so two resets can't leave the relay on one
	// recipient and state.db holding the other identity.
	m.keyMu.Lock()
	defer m.keyMu.Unlock()
	fresh, err := m.store.GetWebhookInboxByID(r.Context(), inbox.ID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	inbox = fresh
	// A key ocman generates is staged, so it must also be promoted, however
	// the request asked for it.
	generated := req.Recipient == ""
	if generated {
		if inbox.PendingIdentity == "" {
			id, err := age.GenerateX25519Identity()
			if err != nil {
				httpx.ServerError(w, "generating webhook key", err)
				return
			}
			inbox.PendingIdentity = id.String()
			if err := m.store.SetWebhookInboxPendingKey(r.Context(), inbox.ID, inbox.PendingIdentity); err != nil {
				httpx.ServerError(w, "staging webhook key", err)
				return
			}
		}
		id, err := age.ParseX25519Identity(inbox.PendingIdentity)
		if err != nil {
			httpx.ServerError(w, "reading staged webhook key", err)
			return
		}
		req.Recipient = id.Recipient().String()
	}
	// One budget for all relay I/O while keyMu is held.
	ctx, cancel := context.WithTimeout(r.Context(), m.relayBudget())
	defer cancel()
	client := m.relayClient(inbox.RelayURL)
	version, err := client.RotateInbox(ctx, inbox.ID, inbox.ManagementToken, req.Recipient)
	switch {
	case err == nil && generated:
		if _, err := m.store.PromoteWebhookInboxPendingKey(r.Context(), inbox.ID, inbox.PendingIdentity, version); err != nil {
			httpx.ServerError(w, "saving webhook key", err)
			return
		}
	case err == nil:
		if err := m.store.UpdateWebhookInboxKey(r.Context(), inbox.ID, inbox.Identity, version); err != nil {
			httpx.ServerError(w, "saving webhook key", err)
			return
		}
	case generated && ctx.Err() == nil:
		// The reply was lost but budget remains: ask the relay whether it
		// took the staged key. Only a positive match counts.
		if adopted := reconcilePendingKey(ctx, m.store, client, inbox); adopted.PendingIdentity == "" && adopted.KeyVersion > inbox.KeyVersion {
			version, err = adopted.KeyVersion, nil
		}
	}
	if err != nil {
		httpx.ServerError(w, "rotating webhook inbox", err)
		return
	}
	httpx.WriteJSON(w, struct {
		KeyVersion int  `json:"keyVersion"`
		Reset      bool `json:"reset"`
	}{version, req.Reset})
}

// reconcilePendingKey promotes the staged identity when the relay's
// management view names its recipient, and otherwise leaves everything as
// is: a snapshot showing another recipient may predate a commit still in
// flight. Promotion is conditional on the stage and an older stored
// version, so a caller without keyMu (the poller) holding a stale
// snapshot cannot overwrite a reset that completed meanwhile; on a miss
// the current row is returned.
func reconcilePendingKey(ctx context.Context, store *state.DB, client share.RelayClient, inbox state.WebhookInbox) state.WebhookInbox {
	if inbox.PendingIdentity == "" {
		return inbox
	}
	id, err := age.ParseX25519Identity(inbox.PendingIdentity)
	if err != nil {
		return inbox
	}
	info, err := client.InboxInfo(ctx, inbox.ID, inbox.ManagementToken)
	if err != nil || info.Recipient != id.Recipient().String() {
		return inbox
	}
	promoted, err := store.PromoteWebhookInboxPendingKey(ctx, inbox.ID, inbox.PendingIdentity, info.KeyVersion)
	if err != nil {
		return inbox
	}
	if !promoted {
		if current, err := store.GetWebhookInboxByID(ctx, inbox.ID); err == nil {
			return current
		}
		return inbox
	}
	inbox.Identity, inbox.KeyVersion, inbox.PendingIdentity = inbox.PendingIdentity, info.KeyVersion, ""
	return inbox
}
