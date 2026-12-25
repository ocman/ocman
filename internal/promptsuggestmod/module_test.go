package promptsuggestmod

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/module/moduletest"
)

type fakeStore struct {
	mu             sync.Mutex
	value          string
	getErr, setErr error
}

func (f *fakeStore) GetSetting(context.Context, string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.value, f.value != "", f.getErr
}

func (f *fakeStore) SetSetting(_ context.Context, _, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr == nil {
		f.value = value
	}
	return f.setErr
}

const path = "/api/settings/prompt-suggestions"

func TestFailedSaveKeepsSavedAndPublishedInStep(t *testing.T) {
	broken := errors.New("broken")
	for _, from := range []string{"true", "false"} {
		for _, tt := range []struct {
			name                       string
			getErr, setErr, publishErr error
		}{{name: "read", getErr: broken}, {name: "save", setErr: broken}, {name: "publish", publishErr: broken}} {
			t.Run(from+" "+tt.name, func(t *testing.T) {
				store := &fakeStore{value: from, getErr: tt.getErr, setErr: tt.setErr}
				published := from == "true"
				m := NewModule(Deps{Store: store, Publish: func(enabled bool) error {
					if enabled && store.value != "true" {
						t.Error("supervisors could read an opt-in that is not saved")
					}
					if tt.publishErr == nil {
						published = enabled
					}
					return tt.publishErr
				}})
				body := `{"enabled":true}`
				if from == "true" {
					body = `{"enabled":false}`
				}
				if rec := moduletest.Do(moduletest.Mount(m), http.MethodPost, path, body, ""); rec.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d", rec.Code)
				}
				if store.value != from || published != (from == "true") {
					t.Fatalf("saved %s, published %v after a failed change from %s", store.value, published, from)
				}
			})
		}
	}
}

func TestFailedRestoreStillReportsTheSaveError(t *testing.T) {
	calls := 0
	m := NewModule(Deps{Store: &fakeStore{value: "true", setErr: errors.New("broken")}, Publish: func(bool) error {
		if calls++; calls > 1 {
			return errors.New("still broken")
		}
		return nil
	}})
	if rec := moduletest.Do(moduletest.Mount(m), http.MethodPost, path, `{"enabled":false}`, ""); rec.Code != http.StatusInternalServerError || calls != 2 {
		t.Fatalf("status = %d after %d publications", rec.Code, calls)
	}
}

// An opt-in stalled while publishing must not overwrite a later opt-out.
func TestOverlappingSavesEndInStep(t *testing.T) {
	store := &fakeStore{}
	published := false
	entered, release := make(chan struct{}), make(chan struct{})
	m := NewModule(Deps{Store: store, Publish: func(enabled bool) error {
		if enabled {
			close(entered)
			<-release
		}
		published = enabled
		return nil
	}})
	mux := moduletest.Mount(m)
	var wg sync.WaitGroup
	post := func(body string) {
		wg.Go(func() { moduletest.Do(mux, http.MethodPost, path, body, "") })
	}
	post(`{"enabled":true}`)
	<-entered
	post(`{"enabled":false}`)
	close(release)
	wg.Wait()
	if store.value != "false" || published {
		t.Fatalf("saved %s, published %v", store.value, published)
	}
}

func TestStartPublishesTheSavedSetting(t *testing.T) {
	var got []bool
	publish := func(enabled bool) error { got = append(got, enabled); return errors.New("logged, not fatal") }
	for _, store := range []Store{&fakeStore{value: "true"}, &fakeStore{}, &fakeStore{getErr: errors.New("unreadable")}, nil} {
		if err := NewModule(Deps{Store: store, Publish: publish}).Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || !got[0] || got[1] {
		t.Fatalf("published %v", got)
	}
}

func TestSettingNeedsAStore(t *testing.T) {
	rec := moduletest.Do(moduletest.Mount(NewModule(Deps{})), http.MethodGet, path, "", "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "not available") {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
}

// A read during a save that rolls back must not report the value taken back.
func TestReadWaitsForARollback(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	mux := moduletest.Mount(NewModule(Deps{Store: &fakeStore{}, Publish: func(bool) error {
		close(entered)
		<-release
		return errors.New("broken")
	}}))
	var wg sync.WaitGroup
	wg.Go(func() { moduletest.Do(mux, http.MethodPost, path, `{"enabled":true}`, "") })
	<-entered
	read := make(chan string, 1)
	wg.Go(func() { read <- moduletest.Do(mux, http.MethodGet, path, "", "").Body.String() })
	var body string
	select {
	case body = <-read: // answered mid-save
		close(release)
	case <-time.After(100 * time.Millisecond):
		close(release)
		body = <-read
	}
	wg.Wait()
	if !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("read during a rolled back save = %s", body)
	}
}
