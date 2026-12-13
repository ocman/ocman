package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/ocman/ocman/internal/relay"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

// Lost-reply modes for rotate requests sent through a lossyRelay. In every
// mode the inner relay commits the rotation first.
const (
	passThrough = iota
	dropReply   // the connection is cut: the client fails at once
	stallReply  // the reply never comes: the client runs out of time
)

// lossyRelay fronts a real share relay and loses rotate replies after the
// inner relay committed them: the race rotation staging exists for.
type lossyRelay struct {
	inner    *httptest.Server
	proxy    *httputil.ReverseProxy
	released chan struct{}
	mu       sync.Mutex
	mode     int
}

func (s *lossyRelay) setMode(mode int) {
	s.mu.Lock()
	s.mode = mode
	s.mu.Unlock()
}

func (s *lossyRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	if mode == passThrough || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/rotate") {
		s.proxy.ServeHTTP(w, r)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
	req, _ := http.NewRequest(http.MethodPost, s.inner.URL+r.URL.Path, bytes.NewReader(body))
	req.Header.Set("Authorization", r.Header.Get("Authorization"))
	if resp, err := http.DefaultClient.Do(req); err == nil { // the inner relay commits here
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if mode == dropReply {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
		return
	}
	<-s.released
}

// lossyRelayPair returns the lossy front, the real relay behind it, and a
// registered inbox saved in m that talks to the front.
func lossyRelayPair(t *testing.T, m *Module) (*lossyRelay, *httptest.Server, share.InboxAllocation, *age.X25519Identity) {
	t.Helper()
	store, err := share.NewDiskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server, err := relay.New(relay.Config{Store: store, EnrollmentToken: "enroll"})
	if err != nil {
		t.Fatal(err)
	}
	inner := httptest.NewServer(server)
	lossy := &lossyRelay{inner: inner, released: make(chan struct{})}
	lossy.proxy = &httputil.ReverseProxy{Rewrite: func(req *httputil.ProxyRequest) {
		req.Out.URL.Scheme = "http"
		req.Out.URL.Host = inner.Listener.Addr().String()
	}}
	outer := httptest.NewServer(lossy)
	t.Cleanup(func() { close(lossy.released); outer.Close(); inner.Close() })
	first, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	allocation, err := (share.RelayClient{BaseURL: inner.URL}).RegisterInboxWithSecret(t.Context(), first.Recipient().String(), "enroll", "", "")
	if err != nil {
		t.Fatal(err)
	}
	saveInbox(t, m, allocation, outer.URL, first.String())
	return lossy, inner, allocation, first
}

func saveInbox(t *testing.T, m *Module, allocation share.InboxAllocation, relayURL, identity string) {
	t.Helper()
	inbox := state.WebhookInbox{ID: allocation.ID, Name: allocation.ID, RoutineID: allocation.ID, RelayURL: relayURL,
		ManagementToken: allocation.ManagementToken, FetchToken: allocation.FetchToken,
		AcknowledgmentToken: allocation.AcknowledgmentToken, Identity: identity, IngestionURL: allocation.IngestionURL, KeyVersion: allocation.KeyVersion}
	if err := m.store.SaveWebhookInbox(t.Context(), inbox); err != nil {
		t.Fatal(err)
	}
}

func relayRecipient(t *testing.T, url string, allocation share.InboxAllocation) (string, int) {
	t.Helper()
	info, err := (share.RelayClient{BaseURL: url}).InboxInfo(t.Context(), allocation.ID, allocation.ManagementToken)
	if err != nil {
		t.Fatal(err)
	}
	return info.Recipient, info.KeyVersion
}

func recipientOf(t *testing.T, identity string) string {
	t.Helper()
	id, err := age.ParseX25519Identity(identity)
	if err != nil {
		t.Fatal(err)
	}
	return id.Recipient().String()
}

func loadInbox(t *testing.T, m *Module, id string) state.WebhookInbox {
	t.Helper()
	inbox, err := m.store.GetWebhookInboxByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return inbox
}

func ingest(t *testing.T, relayURL string, allocation share.InboxAllocation, body string) string {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, relayURL+allocation.IngestionURL, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("ingest status %d", resp.StatusCode)
	}
	var result struct {
		DeliveryID string `json:"deliveryId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result.DeliveryID
}

func poll(t *testing.T, m *Module, id string) {
	t.Helper()
	if err := (&Poller{Store: m.store, Inbox: loadInbox(t, m, id), Routines: &fakeRoutines{}}).Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func decrypted(t *testing.T, m *Module, inboxID, deliveryID, body string) bool {
	t.Helper()
	deliveries, err := m.store.ListWebhookDeliveries(t.Context(), inboxID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range deliveries {
		if delivery.DeliveryID == deliveryID && delivery.Accepted && delivery.Body == body {
			return true
		}
	}
	return false
}

// The relay commits a reset and the connection then drops: the handler
// still has budget, sees its staged recipient in the management view, and
// adopts it.
func TestWebhookRotateDroppedReplyAdoptsStagedKey(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 2 * time.Second
	lossy, inner, allocation, first := lossyRelayPair(t, m)
	lossy.setMode(dropReply)
	rec := bounded(t, 10*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/"+allocation.ID, `{"reset":true}`)
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"keyVersion":2`) {
		t.Fatalf("dropped-reply rotate = %d %s, want 200 v2", rec.Code, rec.Body.String())
	}
	loaded := loadInbox(t, m, allocation.ID)
	recipient, version := relayRecipient(t, inner.URL, allocation)
	if loaded.Identity == first.String() || recipientOf(t, loaded.Identity) != recipient || loaded.PendingIdentity != "" || loaded.KeyVersion != version {
		t.Fatalf("ocman keeps %+v, relay enforces %q v%d", loaded, recipient, version)
	}
}

// The relay commits a reset and the reply misses the deadline. The request
// fails, but the key the relay took stays staged and the next poll adopts
// it, so a delivery encrypted to it is decrypted.
func TestWebhookRotateStalledReplyKeepsKeyForPoller(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 150 * time.Millisecond
	lossy, inner, allocation, first := lossyRelayPair(t, m)
	lossy.setMode(stallReply)
	rec := bounded(t, 10*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/"+allocation.ID, `{"reset":true}`)
	})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("stalled-reply rotate = %d %s, want 500", rec.Code, rec.Body.String())
	}
	staged := loadInbox(t, m, allocation.ID)
	recipient, _ := relayRecipient(t, inner.URL, allocation)
	if staged.Identity != first.String() || staged.PendingIdentity == "" || recipientOf(t, staged.PendingIdentity) != recipient {
		t.Fatalf("the key the relay took was not kept: %+v, relay %q", staged, recipient)
	}
	delivery := ingest(t, inner.URL, allocation, "new-recipient")
	lossy.setMode(passThrough)
	poll(t, m, allocation.ID)
	if loaded := loadInbox(t, m, allocation.ID); loaded.Identity != staged.PendingIdentity || loaded.PendingIdentity != "" || loaded.KeyVersion != 2 {
		t.Fatalf("poller did not adopt the committed key: %+v", loaded)
	}
	if !decrypted(t, m, allocation.ID, delivery, "new-recipient") {
		t.Fatal("delivery encrypted to the committed recipient was not decrypted")
	}
}

// An empty recipient without reset still has ocman generate the key, so a
// successful rotate must promote it: deliveries to the new recipient decrypt.
func TestWebhookRotateEmptyRecipientPromotesGeneratedKey(t *testing.T) {
	m, handler := testModule(t)
	_, inner, allocation, first := lossyRelayPair(t, m)
	if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/"+allocation.ID, `{"recipient":""}`); rec.Code != http.StatusOK {
		t.Fatalf("rotate = %d %s", rec.Code, rec.Body.String())
	}
	loaded := loadInbox(t, m, allocation.ID)
	recipient, version := relayRecipient(t, inner.URL, allocation)
	if loaded.Identity == first.String() || recipientOf(t, loaded.Identity) != recipient || loaded.PendingIdentity != "" || loaded.KeyVersion != version {
		t.Fatalf("ocman keeps %+v, relay enforces %q v%d", loaded, recipient, version)
	}
	delivery := ingest(t, inner.URL, allocation, "generated-key")
	poll(t, m, allocation.ID)
	if !decrypted(t, m, allocation.ID, delivery, "generated-key") {
		t.Fatal("delivery encrypted to the generated recipient was not decrypted")
	}
}

// outageRelay accepts connections but answers nothing while down; those
// requests are dropped, never applied, so the test alone decides what the
// relay committed during the outage. Once up it serves the management view
// from that state and rotates normally.
type outageRelay struct {
	mu         sync.Mutex
	isUp       bool
	dead       chan struct{}
	recipient  string
	keyVersion int
	rotated    []string
}

func newOutageRelay(t *testing.T, recipient string) (*outageRelay, string) {
	t.Helper()
	o := &outageRelay{dead: make(chan struct{}), recipient: recipient, keyVersion: 1}
	server := httptest.NewServer(o)
	t.Cleanup(func() { close(o.dead); server.Close() })
	return o, server.URL
}

func (o *outageRelay) up() {
	o.mu.Lock()
	o.isUp = true
	o.mu.Unlock()
}

func (o *outageRelay) commit(recipient string, version int) {
	o.mu.Lock()
	o.recipient, o.keyVersion = recipient, version
	o.mu.Unlock()
}

func (o *outageRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	isUp := o.isUp
	o.mu.Unlock()
	if !isUp {
		<-o.dead
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/deliveries"):
		_, _ = io.WriteString(w, `{"deliveries":[]}`)
	case r.Method == http.MethodGet:
		_, _ = io.WriteString(w, `{"recipient":"`+o.recipient+`","keyVersion":`+strconv.Itoa(o.keyVersion)+`}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rotate"):
		var body struct{ Recipient string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		o.keyVersion++
		o.recipient = body.Recipient
		o.rotated = append(o.rotated, body.Recipient)
		_, _ = io.WriteString(w, `{"keyVersion":`+strconv.Itoa(o.keyVersion)+`}`)
	default:
		http.NotFound(w, r)
	}
}

// Ordering 1: the relay may have committed a reset whose reply was lost,
// and a retry cannot reach the management view either. The retry must
// reuse the staged key, not overwrite it with a fresh one, so that the key
// the relay took is kept whatever it did.
func TestWebhookRotateRetryReusesUnconfirmedStagedKey(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	old := mustIdentity(t)
	outage, url := newOutageRelay(t, recipientOf(t, old))
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, url, old)

	var staged string
	for attempt := range 2 {
		if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`); rec.Code != http.StatusInternalServerError {
			t.Fatalf("outage rotate %d = %d %s, want 500", attempt, rec.Code, rec.Body.String())
		}
		inbox := loadInbox(t, m, "inbox")
		if inbox.Identity != old || inbox.PendingIdentity == "" || (staged != "" && inbox.PendingIdentity != staged) {
			t.Fatalf("outage rotate %d replaced the staged key: first %q, now %+v", attempt, staged, inbox)
		}
		staged = inbox.PendingIdentity
	}
	// The first attempt had committed on the relay.
	outage.commit(recipientOf(t, staged), 2)
	outage.up()
	if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`); rec.Code != http.StatusOK {
		t.Fatalf("post-outage rotate = %d %s", rec.Code, rec.Body.String())
	}
	if inbox := loadInbox(t, m, "inbox"); inbox.Identity != staged || inbox.PendingIdentity != "" || inbox.KeyVersion != 3 {
		t.Fatalf("post-outage rotate: staged %q, got %+v", staged, inbox)
	}
	if len(outage.rotated) != 1 || outage.rotated[0] != recipientOf(t, staged) {
		t.Fatalf("relay rotated to %v, want only the staged recipient", outage.rotated)
	}
}

// Ordering 2: a management read that still shows the old recipient may
// predate a commit in flight, so it must not clear the stage; once the
// commit shows, the poller adopts the key.
func TestWebhookStaleManagementReadKeepsStagedKey(t *testing.T) {
	m, _ := testModule(t)
	old, pending := mustIdentity(t), mustIdentity(t)
	outage, url := newOutageRelay(t, recipientOf(t, old))
	outage.up()
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, url, old)
	if err := m.store.SetWebhookInboxPendingKey(t.Context(), "inbox", pending); err != nil {
		t.Fatal(err)
	}
	poll(t, m, "inbox")
	if inbox := loadInbox(t, m, "inbox"); inbox.Identity != old || inbox.PendingIdentity != pending {
		t.Fatalf("a stale read disturbed the stage: %+v", inbox)
	}
	outage.commit(recipientOf(t, pending), 2)
	poll(t, m, "inbox")
	if inbox := loadInbox(t, m, "inbox"); inbox.Identity != pending || inbox.PendingIdentity != "" || inbox.KeyVersion != 2 {
		t.Fatalf("the committed key was not adopted: %+v", inbox)
	}
}

// A relay that answered with a refusal leaves the current key live; the
// stage is kept for the next reset to reuse.
func TestWebhookRotateRejectionKeepsCurrentKey(t *testing.T) {
	m, handler := testModule(t)
	old := mustIdentity(t)
	relayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"recipient":"`+recipientOf(t, old)+`","keyVersion":1}`)
			return
		}
		http.Error(w, "rotate refused", http.StatusInternalServerError)
	}))
	t.Cleanup(relayServer.Close)
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, relayServer.URL, old)
	if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`); rec.Code != http.StatusInternalServerError {
		t.Fatalf("refused rotate = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if inbox := loadInbox(t, m, "inbox"); inbox.Identity != old || inbox.KeyVersion != 1 || inbox.PendingIdentity == "" {
		t.Fatalf("refused rotate disturbed the key: %+v", inbox)
	}
}

// The poller does not hold keyMu: a promotion from its stale snapshot must
// not overwrite a reset that completed after the snapshot was taken.
func TestWebhookPollerStalePromotionCannotOverwriteCompletedReset(t *testing.T) {
	m, _ := testModule(t)
	old, staleA, completedB := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	// The relay's view still names A at v2, as it did when the poller looked.
	view, url := newOutageRelay(t, recipientOf(t, staleA))
	view.commit(recipientOf(t, staleA), 2)
	view.up()
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, url, old)
	if err := m.store.SetWebhookInboxPendingKey(t.Context(), "inbox", staleA); err != nil {
		t.Fatal(err)
	}
	snapshot := loadInbox(t, m, "inbox")
	// A reset completes meanwhile: A was promoted, then B rotated in.
	if ok, err := m.store.PromoteWebhookInboxPendingKey(t.Context(), "inbox", staleA, 2); err != nil || !ok {
		t.Fatalf("promote A = %v %v", ok, err)
	}
	if err := m.store.UpdateWebhookInboxKey(t.Context(), "inbox", completedB, 3); err != nil {
		t.Fatal(err)
	}
	got := reconcilePendingKey(t.Context(), m.store, m.relayClient(url), snapshot)
	if inbox := loadInbox(t, m, "inbox"); inbox.Identity != completedB || inbox.KeyVersion != 3 || got.Identity != completedB || got.KeyVersion != 3 {
		t.Fatalf("stale promotion overwrote the completed reset: stored %+v, returned %+v", inbox, got)
	}
}
