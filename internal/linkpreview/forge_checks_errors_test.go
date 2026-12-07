package linkpreview

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge/github"
)

func TestChecksProviderBackoff(t *testing.T) {
	for _, gitea := range []bool{false, true} {
		t.Run(fmt.Sprint(gitea), func(t *testing.T) {
			calls := 0
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer api.Close()
			base := api.URL
			if gitea {
				base += "/api/v1"
			}
			svc := New(nil, api.Client(), Forge{ID: "github", Host: "github.com", APIBase: base, Gitea: gitea})
			now := time.Now()
			svc.now = func() time.Time { return now }
			ref := Ref{Provider: "github", Kind: "checks", ID: "o/r@abc123"}
			ctx := WithOwnerAccess(context.Background())
			svc.resolve(ctx, "", "local", ref)
			count := calls
			now = now.Add(90 * time.Second)
			svc.resolve(WithPreviewRefresh(ctx), "", "local", ref)
			if calls != count {
				t.Fatal("provider backoff was shortened to one minute")
			}
			now = now.Add(40 * time.Second)
			svc.resolve(ctx, "", "local", ref)
			if calls == count {
				t.Fatal("provider backoff never expired")
			}
		})
	}
}

func TestChecksDefaultTransportAndConnectionError(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"total_count":0,"statuses":[],"check_runs":[]}`)
	}))
	defer api.Close()
	f := Forge{APIBase: api.URL}
	client := &API{client: &http.Client{Timeout: time.Second}}
	p, err := f.fetchChecks(context.Background(), client, "o/r", "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if p.Checks.Checks == nil {
		t.Fatal("empty checks must encode as an array, not null")
	}
	api.Close()
	if _, err := f.fetchChecks(github.WithRefresh(context.Background()), client, "o/r", "abc123"); err == nil {
		t.Fatal("connection failure was ignored")
	}
}
