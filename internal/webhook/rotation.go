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
// ambiguous, not a refusal — and the freshly generated private key must
// not die with the request: deliveries land encrypted to the recipient the
// relay took. A generated identity is therefore staged in state.db before
// the call; the reply, or the relay's management view when the reply is
// lost, confirms which identity is live.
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
	// A previous rotation may have committed after its request's deadline.
	// Reconcile the staged key before starting a new one.
	inbox = reconcilePendingKey(r.Context(), m.store, m.relayClient(inbox.RelayURL), inbox, true)
	if req.Recipient == "" {
		id, err := age.GenerateX25519Identity()
		if err != nil {
			httpx.ServerError(w, "generating webhook key", err)
			return
		}
		req.Recipient = id.Recipient().String()
		inbox.Identity = id.String()
		inbox.PendingIdentity = id.String()
		if err := m.store.SetWebhookInboxPendingKey(r.Context(), inbox.ID, inbox.PendingIdentity); err != nil {
			httpx.ServerError(w, "staging webhook key", err)
			return
		}
	}
	version, err := m.relayClient(inbox.RelayURL).RotateInbox(r.Context(), inbox.ID, inbox.ManagementToken, req.Recipient)
	if err == nil {
		inbox.KeyVersion = version
		if err := m.store.UpdateWebhookInboxKey(r.Context(), inbox.ID, inbox.Identity, version); err != nil {
			httpx.ServerError(w, "saving webhook key", err)
			return
		}
	}
	if err != nil && inbox.PendingIdentity != "" {
		// The reply was lost; ask the relay itself whether it took the
		// staged key before reporting failure. A promoted key (the version
		// moved and the stage was consumed) means the rotation landed.
		if adopted := reconcilePendingKey(r.Context(), m.store, m.relayClient(inbox.RelayURL), inbox, true); adopted.PendingIdentity == "" && adopted.KeyVersion > inbox.KeyVersion {
			inbox = adopted
			err = nil
		}
	}
	if err != nil {
		httpx.ServerError(w, "rotating webhook inbox", err)
		return
	}
	httpx.WriteJSON(w, struct {
		KeyVersion int  `json:"keyVersion"`
		Reset      bool `json:"reset"`
	}{inbox.KeyVersion, req.Reset})
}

// reconcilePendingKey asks the relay's management view whether it applied
// the staged rotation. Applied: promote the staged identity and record the
// relay's key version. Not applied and the relay answered: discard the
// stage, keeping the current key live. The relay won't answer: keep the
// stage so the key survives for a later reconcile (rotate or poll).
// discard says whether an answered "not applied" may clear the stage:
// rotate passes true under keyMu; the poller passes false, as its view is
// read-only and cannot rule out a rotation still in flight.
func reconcilePendingKey(ctx context.Context, store *state.DB, client share.RelayClient, inbox state.WebhookInbox, discard bool) state.WebhookInbox {
	if inbox.PendingIdentity == "" {
		return inbox
	}
	clear := func() {
		_ = store.SetWebhookInboxPendingKey(ctx, inbox.ID, "")
		inbox.PendingIdentity = ""
	}
	id, err := age.ParseX25519Identity(inbox.PendingIdentity)
	if err != nil {
		if discard {
			clear()
		}
		return inbox
	}
	info, err := client.InboxInfo(ctx, inbox.ID, inbox.ManagementToken)
	if err != nil {
		return inbox
	}
	if info.Recipient != id.Recipient().String() {
		if discard {
			clear()
		}
		return inbox
	}
	if err := store.UpdateWebhookInboxKey(ctx, inbox.ID, inbox.PendingIdentity, info.KeyVersion); err != nil {
		return inbox
	}
	inbox.Identity, inbox.KeyVersion, inbox.PendingIdentity = inbox.PendingIdentity, info.KeyVersion, ""
	return inbox
}
