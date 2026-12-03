// Package webhook consumes encrypted relay inboxes on their owning ocman.
package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"filippo.io/age"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

const PollInterval = 15 * time.Second

// A pass can launch routines and drain several pages, so its budget is longer
// than one relay request. Expiry cancels the pass, not the poller's lifetime.
const pollTimeout = 2 * time.Minute

type Poller struct {
	Store    *state.DB
	Inbox    state.WebhookInbox
	HTTP     *http.Client
	Now      func() time.Time
	Routines RoutineDispatcher
}

// ErrInboxGone stops a poller whose inbox was revoked.
var ErrInboxGone = errors.New("webhook inbox no longer exists")

func (p *Poller) Run(ctx context.Context) {
	name := "webhook-poll." + p.Inbox.ID
	defer module.StopSchedule(ctx, name)
	delay := PollInterval
	failing := false
	for {
		gone := false
		var pollErr error
		err := module.RunScheduled(ctx, module.Schedule{Name: name, Title: "Poll webhook inbox", Scope: "Webhook inbox " + p.Inbox.ID, Interval: PollInterval}, func(ctx context.Context) error {
			err := p.Poll(ctx)
			pollErr = err
			gone = errors.Is(err, ErrInboxGone)
			if err != nil && !gone {
				var relayErr *share.RelayError
				if errors.As(err, &relayErr) && relayErr.Status != 0 {
					return fmt.Errorf("webhook inbox polling failed: HTTP %d", relayErr.Status)
				}
				return errors.New("webhook inbox polling failed")
			}
			return nil
		})
		if gone || ctx.Err() != nil {
			return
		}
		wait := PollInterval
		if err != nil {
			if !failing {
				// Never log response bodies, endpoints or raw observer errors.
				entry := log.WithField("job", name)
				var relayErr *share.RelayError
				if errors.As(pollErr, &relayErr) {
					entry = entry.WithField("status", relayErr.Status)
				}
				entry.Warn("webhook inbox polling iteration failed")
			}
			failing = true
			wait = delay
			delay = min(delay*2, 5*time.Minute)
		} else {
			failing = false
			delay = PollInterval
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// RegisterStandalone registers a named inbox that no routine owns; routines
// subscribe to it separately.
func RegisterStandalone(ctx context.Context, store *state.DB, name, relayURL, enrollmentToken, secret, secretHeader string, client *http.Client) (state.WebhookInbox, error) {
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return state.WebhookInbox{}, fmt.Errorf("generating webhook identity: %w", err)
	}
	allocation, err := (share.RelayClient{BaseURL: relayURL, HTTP: client}).RegisterInboxWithSecret(ctx, identity.Recipient().String(), enrollmentToken, secret, secretHeader)
	if err != nil {
		return state.WebhookInbox{}, err
	}
	inbox := state.WebhookInbox{ID: allocation.ID, Name: name, RoutineID: allocation.ID, RelayURL: relayURL,
		ManagementToken: allocation.ManagementToken, FetchToken: allocation.FetchToken,
		AcknowledgmentToken: allocation.AcknowledgmentToken, Identity: identity.String(),
		IngestionURL: allocation.IngestionURL, KeyVersion: allocation.KeyVersion}
	if secret != "" {
		inbox.SecretHeader, inbox.Secret = allocation.SecretHeader, secret
	}
	if err := store.SaveWebhookInbox(ctx, inbox); err != nil {
		return state.WebhookInbox{}, err
	}
	return inbox, nil
}

// Poll traverses the complete relay cursor range. A bad delivery is recorded
// and skipped, so it cannot block newer deliveries behind it.
func (p *Poller) Poll(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	// Reload so a key rotation takes effect and a revoked inbox stops polling.
	switch inbox, err := p.Store.GetWebhookInboxByID(ctx, p.Inbox.ID); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrInboxGone
	case err == nil:
		p.Inbox = inbox
	}
	client := share.NewRelayClient(p.Inbox.RelayURL)
	if p.HTTP != nil {
		client.HTTP = p.HTTP
	}
	// A rotation staged before its request timed out may have committed on
	// the relay in the meantime. Adopt its identity so deliveries accepted
	// under the new recipient can be decrypted. Never discard here: this
	// view cannot tell a committed rotation from one still in flight.
	p.Inbox = reconcilePendingKey(ctx, p.Store, client, p.Inbox, false)
	identity, err := age.ParseX25519Identity(p.Inbox.Identity)
	if err != nil {
		return fmt.Errorf("parsing webhook identity: %w", err)
	}
	cursor := ""
	for {
		page, err := client.ListInboxDeliveries(ctx, p.Inbox.ID, p.Inbox.FetchToken, cursor)
		if err != nil {
			return err
		}
		for _, delivery := range page.Deliveries {
			allowed, err := p.Store.WebhookDeliveryRetryAllowed(ctx, p.Inbox.ID, delivery.ID, now())
			if err != nil {
				return err
			}
			if !allowed {
				continue
			}
			ciphertext, err := client.FetchInboxDelivery(ctx, p.Inbox.ID, delivery.ID, p.Inbox.FetchToken)
			if err == nil {
				var envelope share.InboxEnvelope
				envelope, err = share.DecryptInboxEnvelope(identity, p.Inbox.ID, delivery.ID, ciphertext)
				if err == nil {
					headers, _ := json.Marshal(envelope.Request.Header) // relay already dropped credential headers
					query, _ := json.Marshal(envelope.Request.Query)
					if _, dispatchErr := p.Store.AcceptWebhookDelivery(ctx, p.Inbox.ID, delivery.ID, envelope.Request.Method+" webhook", string(envelope.Body), string(headers), string(query), envelope.Request.ReceivedAt); dispatchErr != nil {
						err = dispatchErr
					} else if p.Routines != nil {
						err = Dispatch(ctx, p.Store, p.Routines, p.Inbox.ID, delivery.ID, envelope, now())
					}
					if err == nil {
						err = client.AcknowledgeInboxDelivery(ctx, p.Inbox.ID, delivery.ID, p.Inbox.AcknowledgmentToken)
					}
				}
			}
			if err != nil {
				if recordErr := p.Store.RecordWebhookDeliveryError(ctx, p.Inbox.ID, delivery.ID, err.Error(), now()); recordErr != nil {
					return recordErr
				}
			}
		}
		if page.Cursor == "" {
			return nil
		}
		cursor = page.Cursor
	}
}
