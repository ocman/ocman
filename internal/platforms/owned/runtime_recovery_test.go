package owned

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type runtimeRecoveryNative struct {
	*nativePlatform
	identities []db.Session
	seen       string
}

func (p *runtimeRecoveryNative) GetSessionIdentities(context.Context) ([]db.Session, error) {
	return p.identities, nil
}
func (p *runtimeRecoveryNative) GetSessionLifecycle(_ context.Context, id string) (db.SessionLifecycle, error) {
	p.seen = id
	return db.SessionLifecycle{LatestMessageID: "native-message", LatestMessageFinish: "tool-calls", Status: db.StatusBusy}, nil
}
func (p *runtimeRecoveryNative) SessionSummary(_ context.Context, id string) (*db.Session, error) {
	for _, row := range p.identities {
		if row.ID == id {
			return &row, nil
		}
	}
	return nil, platforms.ErrNotFound
}

func TestRuntimeRecoveryIncludesHiddenRowsAndKeepsNativeMessageEvidence(t *testing.T) {
	a, p, catalogue := fixture(t)
	native := &runtimeRecoveryNative{nativePlatform: p, identities: []db.Session{{ID: "native", Directory: "/repo", Title: "preserved title"}, {ID: "hidden", ParentID: "native", Directory: "/repo"}}}
	a.native = native
	rows, err := a.GetSessionIdentities(t.Context())
	if err != nil || len(rows) != 2 || !identity.IsSessionID(rows[0].ID) || rows[1].ParentID != rows[0].ID {
		t.Fatalf("runtime identity inventory: %+v %v", rows, err)
	}
	if lifecycle, err := a.GetSessionLifecycle(t.Context(), rows[1].ID); err != nil || native.seen != "hidden" || lifecycle.LatestMessageID != "native-message" || lifecycle.LatestMessageFinish != "tool-calls" {
		t.Fatalf("persisted native evidence changed: %+v %v", lifecycle, err)
	}
	if _, err := a.GetSessionLifecycle(t.Context(), "hidden"); !errors.Is(err, sessioncatalog.ErrInvalid) {
		t.Fatalf("raw runtime reference accepted: %v", err)
	}
	if err := catalogue.Scrub(t.Context(), sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: "source"}, "hidden"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetSessionLifecycle(t.Context(), rows[1].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("purged runtime evidence reactivated: %v", err)
	}
	rows, err = a.GetSessionIdentities(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("purged identity returned as recovery candidate: %+v %v", rows, err)
	}
	root, err := catalogue.Get(t.Context(), rows[0].ID)
	if err != nil || root.Title != "preserved title" {
		t.Fatalf("minimal runtime inventory erased catalogue metadata: %+v %v", root, err)
	}
}

func TestRuntimeInventoryFailsClosedOnUnattributedInFlightCreation(t *testing.T) {
	a, p, catalogue := fixture(t)
	native := &runtimeRecoveryNative{nativePlatform: p, identities: []db.Session{{ID: "unattached", Directory: "/repo"}}}
	a.native = native
	if _, _, err := catalogue.Reserve(t.Context(), sessioncatalog.Reservation{OwnerID: "owner", Platform: "test", Directory: "/repo", Origin: sessioncatalog.User, RequestKey: "pending", PayloadHash: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.GetSessionIdentities(t.Context()); !errors.Is(err, sessioncatalog.ErrCreating) || rows != nil {
		t.Fatalf("unattributed creation disappeared from stop fence: %+v %v", rows, err)
	}
}

type openCheckoutNative struct{ *nativePlatform }

func (openCheckoutNative) OpenCheckouts(context.Context) ([]string, error) {
	return []string{"/repo"}, nil
}

func TestOpenCheckoutsComeFromTheAgent(t *testing.T) {
	a, p, _ := fixture(t)
	if dirs, err := a.OpenCheckouts(t.Context()); err != nil || len(dirs) != 0 {
		t.Fatalf("an agent that cannot tell = %q, %v", dirs, err)
	}
	a.native = openCheckoutNative{p}
	if dirs, err := a.OpenCheckouts(t.Context()); err != nil || len(dirs) != 1 || dirs[0] != "/repo" {
		t.Fatalf("open checkouts = %q, %v", dirs, err)
	}
}

type untimedNative struct {
	*maintenanceNative
	probed   []string
	probeErr error
}

func (p *untimedNative) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	p.probed = append(p.probed, id)
	if p.probeErr != nil {
		return nil, p.probeErr
	}
	row, err := p.nativePlatform.SessionIdentityMetadata(ctx, id)
	if row != nil {
		row.TimeCreated = 1234
	}
	return row, err
}

func TestListedSessionWithoutCreationTimeIsBoundWithIt(t *testing.T) {
	a, p, catalogue := fixture(t)
	native := &untimedNative{maintenanceNative: &maintenanceNative{nativePlatform: p}, probeErr: errors.New("source is busy")}
	a.native = native
	if _, err := a.GetSessionIdentities(t.Context()); !errors.Is(err, native.probeErr) {
		t.Fatalf("bound a session without its creation time: %v", err)
	}
	native.probeErr = nil
	for range 2 {
		rows, err := a.GetSessionIdentities(t.Context())
		if err != nil || len(rows) != 1 {
			t.Fatalf("identities %+v: %v", rows, err)
		}
		if bound, err := catalogue.Get(t.Context(), rows[0].ID); err != nil || bound.CreatedAt != 1234 {
			t.Fatalf("bound creation time %+v: %v", bound, err)
		}
	}
	if len(native.probed) != 2 { // the failed probe and the first binding
		t.Fatalf("probed %v, want no probe for a known session", native.probed)
	}
}

func TestListedSessionUnknownToTheProbeStillProtectsItsCheckout(t *testing.T) {
	a, p, _ := fixture(t)
	a.native = &untimedNative{maintenanceNative: &maintenanceNative{nativePlatform: p}, probeErr: platforms.ErrNotFound}
	if rows, err := a.GetSessionIdentities(t.Context()); err != nil || len(rows) != 1 || rows[0].Directory != "/repo" {
		t.Fatalf("listed session disappeared: %+v %v", rows, err)
	}
}
