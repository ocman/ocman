package previews

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/linkpreview"
)

// A refresh whose review read is rate limited must never present the cached
// approval as fresh: it is marked stale, which the sidebar refuses to act on.
func TestPreviewPRStatusRefreshRejectsStaleApproval(t *testing.T) {
	limited := false
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/reviews") {
			if limited {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `[{"id":1,"user":{"login":"a"},"state":"APPROVED"}]`)
			return
		}
		fmt.Fprint(w, `{"mergeable":true}`)
	}))
	defer api.Close()
	s := newHarness(t).withResolvers(linkpreview.Forge{ID: "github", Host: "github.com", APIBase: api.URL, OwnerToken: "owner"})
	s.Client = api.Client()
	b := newBrowser()
	if rr := b.do(t, s, http.MethodPost, "/api/previews/resolve", `{"text":"https://github.com/o/r/pull/1","prStatus":true}`); !strings.Contains(rr.Body.String(), `"approved":true`) {
		t.Fatalf("warm: %s", rr.Body.String())
	}
	limited = true
	rr := b.do(t, s, http.MethodPost, "/api/previews/resolve", `{"text":"https://github.com/o/r/pull/1","prStatus":true,"refresh":true}`)
	var resp struct{ Previews []linkpreview.Preview }
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || len(resp.Previews) != 1 {
		t.Fatalf("refresh: %s", rr.Body.String())
	}
	if p := resp.Previews[0]; p.PRStatus != nil && p.PRStatus.Approved && !p.Stale {
		t.Fatalf("stale approval served: %s", rr.Body.String())
	}
}
