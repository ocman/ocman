package owned

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

type helperNative struct {
	*nativePlatform
	err     error
	cleaned string
	runs    int
	stop    context.CancelFunc
}

func (p *helperNative) Capabilities() platforms.Capabilities { return platforms.Capabilities{} }

// plainNative can't run a helper, whatever it claims.
type plainNative struct{ *nativePlatform }

func (plainNative) Capabilities() platforms.Capabilities { return platforms.Capabilities{Asides: true} }

func (p *helperNative) RunToolFreeHelper(context.Context, platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	p.runs++
	if p.stop != nil {
		p.stop()
	}
	text := "answer"
	if p.err != nil {
		text = ""
	}
	return &platforms.ToolFreeHelperResult{Text: text, Usage: []platforms.HelperUsage{{Provider: "p", Model: "m", Cost: 1, TokensInput: 5}, {Provider: "p", Model: "unused"}}}, p.err
}

func (p *helperNative) CleanToolFreeHelper(_ context.Context, id string) error {
	p.cleaned = id
	return nil
}

func TestToolFreeHelperRecordsUsageForTheConversation(t *testing.T) {
	a, native, _ := fixture(t)
	publish(t, a, native.rows...)
	rows, err := a.Sessions(t.Context(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	a.native = plainNative{native}
	if _, err := a.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{}); !errors.Is(err, platforms.ErrUnsupported) || a.SupportsToolFreeHelper() || a.Capabilities().Asides {
		t.Fatalf("platform without the guarantee ran a helper: %v", err)
	}
	if err := a.CleanToolFreeHelper(t.Context(), ""); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatal(err)
	}
	p := &helperNative{nativePlatform: native}
	a.native = p
	if !a.SupportsToolFreeHelper() || !a.Capabilities().Asides {
		t.Fatal("support not reported")
	}
	raw, err := sql.Open("sqlite", a.history.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	// A stopped run spent tokens too, even when its caller is gone.
	for _, failure := range []error{nil, context.Canceled} {
		p.err = failure
		ctx, cancel := context.WithCancel(t.Context())
		if failure != nil {
			p.stop = cancel
		}
		req := platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), SessionID: rows[0].ID, Directory: "/repo"}
		if _, err := a.RunToolFreeHelper(ctx, req); !errors.Is(err, failure) {
			t.Fatalf("error = %v, want %v", err, failure)
		}
		cancel()
		suffix, _ := platforms.HelperIDSuffix(req.ID)
		helper := "ocm_" + uuid.MustParse(suffix).String()
		var row struct {
			model, finish string
			cost          float64
			input         int64
		}
		if err := raw.QueryRowContext(t.Context(), `SELECT model,finish,cost,tokens_input FROM message WHERE instance_id=? AND session_id=?`,
			statev2.HelperInstanceID("owner"), helper).Scan(&row.model, &row.finish, &row.cost, &row.input); err != nil {
			t.Fatalf("usage of the run that ended with %v: %v", failure, err)
		}
		// How it ended must not count for or against the conversation.
		if row.model != "m" || row.cost != 1 || row.input != 5 || row.finish != "" {
			t.Fatalf("usage of the run that ended with %v = %+v", failure, row)
		}
		if err := a.CleanToolFreeHelper(t.Context(), req.ID); err != nil || p.cleaned != req.ID {
			t.Fatal(err)
		}
	}
	projects, err := a.history.Projects(t.Context(), "owner")
	if err != nil || len(projects) != 1 || projects[0].SessionCount != 1 || projects[0].TotalCost == 0 {
		t.Fatalf("projects = %+v, %v", projects, err)
	}
	stored, err := a.history.Sessions(t.Context(), statev2.HelperInstanceID("owner"))
	if err != nil || len(stored) == 0 || stored[0].ParentID != rows[0].ID || stored[0].Title != "" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	after, err := a.Sessions(t.Context(), "", 0)
	if err != nil || len(after) != len(rows) {
		t.Fatalf("listing changed: %+v, %v", after, err)
	}
}

// After an account or server was replaced its conversations stay readable, but
// the new one must not be sent them.
func TestToolFreeHelperRefusesARetainedConversation(t *testing.T) {
	a, native, _ := fixture(t)
	publish(t, a, native.rows...)
	if _, err := a.store.Reconcile(t.Context(), sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: "previous"}, []sessioncatalog.NativeSession{{ID: "native", Directory: "/repo"}}); err != nil {
		t.Fatal(err)
	}
	retained, err := a.store.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "test", SourceKey: "previous", NativeID: "native"})
	if err != nil {
		t.Fatal(err)
	}
	p := &helperNative{nativePlatform: native}
	a.native = p
	if _, err := a.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), SessionID: retained.ID}); !errors.Is(err, platforms.ErrHistoryUnavailable) || p.runs != 0 {
		t.Fatalf("ran %d times, %v", p.runs, err)
	}
}
