package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/ocman/ocman/internal/relay"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
)

// stallingRelay fronts a real share relay. While hang is set, rotate
// requests are forwarded to the inner relay — which commits the new
// recipient before answering — but the reply to the client is withheld
// until the test releases it: the commit-then-lost-reply race the
// rotation staging exists for. Everything else is proxied untouched.
type stallingRelay struct {
	inner    *httptest.Server
	proxy    *httputil.ReverseProxy
	released chan struct{}
	mu       sync.Mutex
	hang     bool
}

func (s *stallingRelay) setHang(hang bool) {
	s.mu.Lock()
	s.hang = hang
	s.mu.Unlock()
}

func (s *stallingRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	hang := s.hang
	s.mu.Unlock()
	if !hang || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/rotate") {
		s.proxy.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		http.Error(w, "stalling relay", http.StatusBadGateway)
		return
	}
	req, err := http.NewRequest(http.MethodPost, s.inner.URL+r.URL.Path, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "stalling relay", http.StatusBadGateway)
		return
	}
	req.Header.Set("Authorization", r.Header.Get("Authorization"))
	resp, err := http.DefaultClient.Do(req) // the inner relay commits here
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	<-s.released // the caller only ever sees a timeout
}

func stallingRelayPair(t *testing.T) (*httptest.Server, *httptest.Server) {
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
	stall := &stallingRelay{inner: inner, released: make(chan struct{})}
	stall.proxy = &httputil.ReverseProxy{Director: func(req *http.Request) {
		req.URL.Scheme = "http"
		req.URL.Host = inner.Listener.Addr().String()
	}}
	outer := httptest.NewServer(stall)
	t.Cleanup(func() { close(stall.released); outer.Close(); inner.Close() })
	return outer, inner
}

func registeredInbox(t *testing.T, url string, identity *age.X25519Identity) share.InboxAllocation {
	t.Helper()
	allocation, err := (share.RelayClient{BaseURL: url}).RegisterInboxWithSecret(t.Context(), identity.Recipient().String(), "enroll", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return allocation
}

func relayRecipient(t *testing.T, url, id, token string) (string, int) {
	t.Helper()
	info, err := (share.RelayClient{BaseURL: url}).InboxInfo(t.Context(), id, token)
	if err != nil {
		t.Fatal(err)
	}
	return info.Recipient, info.KeyVersion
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

// The regression the review demanded: the relay commits a reset and the
// reply misses the deadline while the request lives. The staged identity
// must be adopted via the relay's management view, so deliveries accepted
// under the new recipient stay decryptable.
func TestWebhookRotateLateReplyAdoptsStagedKey(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	outer, inner := stallingRelayPair(t)
	first, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	allocation := registeredInbox(t, inner.URL, first)
	saveInbox(t, m, allocation, outer.URL, first.String())

	stalling := outer.Config.Handler.(*stallingRelay)
	stalling.setHang(true)
	rec := bounded(t, 10*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/"+allocation.ID, `{"reset":true}`)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("late-reply rotate = %d %s, want 200 from the management-view adoption", rec.Code, rec.Body.String())
	}
	var body struct{ KeyVersion int }
	if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.KeyVersion != 2 {
		t.Fatalf("late-reply rotate body = %s", rec.Body.String())
	}
	loaded, err := m.store.GetWebhookInboxByID(t.Context(), allocation.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := age.ParseX25519Identity(loaded.Identity)
	if err != nil {
		t.Fatalf("adopted identity: %v", err)
	}
	recipient, version := relayRecipient(t, inner.URL, allocation.ID, allocation.ManagementToken)
	if identity.Recipient().String() != recipient || loaded.PendingIdentity != "" || loaded.KeyVersion != version {
		t.Fatalf("ocman keeps %q v%d (pending %q), relay enforces %q v%d", loaded.Identity, loaded.KeyVersion, loaded.PendingIdentity, recipient, version)
	}
	if loaded.Identity == first.String() {
		t.Fatal("the reset adopted the old identity")
	}
}

// A relay that definitely refused (it answered) must leave the current key
// live and the stage cleared.
func TestWebhookRotateDefiniteRejectionKeepsCurrentKey(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	old, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	relayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rotate"):
			http.Error(w, "rotate refused", http.StatusInternalServerError)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"recipient":"`+old.Recipient().String()+`","keyVersion":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(relayServer.Close)
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, relayServer.URL, old.String())

	if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`); rec.Code != http.StatusInternalServerError {
		t.Fatalf("refused rotate = %d %s, want 500", rec.Code, rec.Body.String())
	}
	loaded, err := m.store.GetWebhookInboxByID(t.Context(), "inbox")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Identity != old.String() || loaded.PendingIdentity != "" || loaded.KeyVersion != 1 {
		t.Fatalf("refused rotate disturbed the key: %+v", loaded)
	}
}

// A staged key from an outage where the relay could not be reached at all
// survives; the next rotation reconciles it before generating a new one,
// so the committed recipient's private key was never lost.
func TestWebhookRotateReconcilesStagedKeyAfterOutage(t *testing.T) {
	m, handler := testModule(t)
	m.relayTimeout = 100 * time.Millisecond
	old, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	phase := &outageRelay{dead: make(chan struct{}), recipient: old.Recipient().String(), keyVersion: 1}
	relayServer := httptest.NewServer(phase)
	t.Cleanup(func() { close(phase.dead); relayServer.Close() })
	saveInbox(t, m, share.InboxAllocation{ID: "inbox", ManagementToken: "manage", KeyVersion: 1}, relayServer.URL, old.String())

	if rec := do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`); rec.Code != http.StatusInternalServerError {
		t.Fatalf("outage rotate = %d %s, want 500", rec.Code, rec.Body.String())
	}
	staged, err := m.store.GetWebhookInboxByID(t.Context(), "inbox")
	if err != nil || staged.PendingIdentity == "" || staged.Identity != old.String() {
		t.Fatalf("outage rotate lost its key: %+v (err %v)", staged, err)
	}

	// The outage ends. The rotate during it had committed on the relay.
	identity, err := age.ParseX25519Identity(staged.PendingIdentity)
	if err != nil {
		t.Fatal(err)
	}
	phase.commit(identity.Recipient().String(), 2)
	phase.up()

	rec := bounded(t, 10*time.Second, func() *httptest.ResponseRecorder {
		return do(t, handler, http.MethodPut, "/api/webhook-inboxes/inbox", `{"reset":true}`)
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("post-outage rotate = %d %s, want 200 (reconcile then rotate)", rec.Code, rec.Body.String())
	}
	loaded, err := m.store.GetWebhookInboxByID(t.Context(), "inbox")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Identity == staged.PendingIdentity || loaded.Identity == old.String() || loaded.PendingIdentity != "" || loaded.KeyVersion != 3 {
		t.Fatalf("post-outage rotate: staged %q, got %+v", staged.PendingIdentity, loaded)
	}
}

// outageRelay accepts connections but answers nothing while down; those
// requests are dropped, never applied, so the test alone decides what the
// relay committed during the outage. Once up it serves the management view
// from that state and rotates normally.
type outageRelay struct {
	mu         sync.Mutex
	isUp       bool
	dead       chan struct{} // closed at cleanup to drop stalled requests
	recipient  string
	keyVersion int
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
	isUp, recipient, version := o.isUp, o.recipient, o.keyVersion
	o.mu.Unlock()
	if !isUp {
		<-o.dead
		return
	}
	switch {
	case r.Method == http.MethodGet:
		_, _ = io.WriteString(w, `{"recipient":"`+recipient+`","keyVersion":`+jsonNumber(version)+`}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rotate"):
		o.mu.Lock()
		o.keyVersion++
		version = o.keyVersion
		var body struct{ Recipient string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		o.recipient = body.Recipient
		o.mu.Unlock()
		_, _ = io.WriteString(w, `{"keyVersion":`+jsonNumber(version)+`}`)
	default:
		http.NotFound(w, r)
	}
}

func jsonNumber(v int) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// The poller adopts a staged key once the relay shows it committed, so a
// lost rotate reply heals without waiting for the user to reset again:
// deliveries accepted under the new recipient decrypt on the next poll.
func TestWebhookPollerAdoptsCommittedStagedKey(t *testing.T) {
	relayStore, err := share.NewDiskStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server, err := relay.New(relay.Config{Store: relayStore, EnrollmentToken: "enroll"})
	if err != nil {
		t.Fatal(err)
	}
	relayServer := httptest.NewServer(server)
	t.Cleanup(relayServer.Close)

	m, _ := testModule(t)
	first, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	allocation := registeredInbox(t, relayServer.URL, first)
	saveInbox(t, m, allocation, relayServer.URL, first.String())

	ingest := func(body string) string {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, relayServer.URL+allocation.IngestionURL, strings.NewReader(body))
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
	ingest("old-recipient")

	// The relay rotates to a fresh recipient; ocman only ever staged the
	// key, as when the rotate reply is lost after the commit.
	second, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	version, err := (share.RelayClient{BaseURL: relayServer.URL}).RotateInbox(t.Context(), allocation.ID, allocation.ManagementToken, second.Recipient().String())
	if err != nil || version != 2 {
		t.Fatalf("relay rotate = %d %v", version, err)
	}
	if err := m.store.SetWebhookInboxPendingKey(t.Context(), allocation.ID, second.String()); err != nil {
		t.Fatal(err)
	}
	newDelivery := ingest("new-recipient")

	stored, err := m.store.GetWebhookInboxByID(t.Context(), allocation.ID)
	if err != nil {
		t.Fatal(err)
	}
	poller := &Poller{Store: m.store, Inbox: stored, Routines: &fakeRoutines{}}
	if err := poller.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	loaded, err := m.store.GetWebhookInboxByID(t.Context(), allocation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Identity != second.String() || loaded.PendingIdentity != "" || loaded.KeyVersion != 2 {
		t.Fatalf("poller did not adopt the committed key: %+v", loaded)
	}
	deliveries, err := m.store.ListWebhookDeliveries(t.Context(), allocation.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var accepted bool
	for _, delivery := range deliveries {
		if delivery.DeliveryID == newDelivery && delivery.Accepted && delivery.Body == "new-recipient" {
			accepted = true
		}
	}
	if !accepted {
		t.Fatalf("delivery encrypted to the new recipient was not decrypted: %+v", deliveries)
	}
}
