package opencode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestStoredDirectoryCatalogPropagatesV2FailuresAndRetries(t *testing.T) {
	for _, endpoint := range []string{"/api/provider", "/api/model", "/api/agent", "/api/command"} {
		for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError, http.StatusOK} {
			t.Run(fmt.Sprintf("%s/%d", endpoint, status), func(t *testing.T) {
				var fail atomic.Bool
				fail.Store(true)
				var failedReads atomic.Int32
				dir := t.TempDir()
				f := newV2Fake(t, true, func(w http.ResponseWriter, r *http.Request) bool {
					if got := r.URL.Query().Get("location[directory]"); got != dir {
						t.Errorf("request escaped directory: %s %q", r.URL.Path, got)
					}
					if r.URL.Path == endpoint && fail.Load() {
						failedReads.Add(1)
						w.WriteHeader(status)
						writeJSONBody(w, `{invalid`)
						return true
					}
					switch r.URL.Path {
					case "/api/agent":
						writeJSONBody(w, `{"data":[{"id":"build","mode":"primary"}]}`)
					case "/api/command":
						writeJSONBody(w, `{"data":[{"name":"check"}]}`)
					case "/api/provider", "/api/model", "/api/skill":
						writeJSONBody(w, `{"data":[]}`)
					case "/api/model/default":
						writeJSONBody(w, `{"data":null}`)
					default:
						return false
					}
					return true
				})
				a := nativeQueueAdapter(t, "catalog-failure", dir, f)
				req := platforms.DirectoryCatalogRequest{Directory: dir, Port: f.Port()}
				got, err := a.DirectoryCatalogFromStored(t.Context(), req, nil, db.SessionDefaults{}, true)
				if err == nil || got != nil || !strings.Contains(err.Error(), dir) || failedReads.Load() != 1 {
					t.Fatalf("failure concealed: catalog=%+v error=%v reads=%d", got, err, failedReads.Load())
				}
				fail.Store(false)
				got, err = a.DirectoryCatalogFromStored(t.Context(), req, nil, db.SessionDefaults{}, true)
				if err != nil || got == nil || !got.LiveConnection || len(got.Agents) != 1 || len(got.Commands) != 1 {
					t.Fatalf("catalog did not recover: %+v %v", got, err)
				}
			})
		}
	}
}

func TestStoredDirectoryCatalogModelsOnly(t *testing.T) {
	for _, endpoint := range []string{"/api/agent", "/api/command", "/api/model"} {
		t.Run(endpoint, func(t *testing.T) {
			var ancillaryReads atomic.Int32
			f := newV2Fake(t, true, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/api/agent", "/api/command":
					ancillaryReads.Add(1)
				}
				if r.URL.Path == endpoint {
					w.WriteHeader(http.StatusInternalServerError)
					writeJSONBody(w, `{}`)
					return true
				}
				switch r.URL.Path {
				case "/api/model":
					writeJSONBody(w, `{"data":[{"id":"review","providerID":"remote"}]}`)
				case "/api/provider", "/api/agent", "/api/command":
					writeJSONBody(w, `{"data":[]}`)
				case "/api/model/default":
					writeJSONBody(w, `{"data":null}`)
				default:
					return false
				}
				return true
			})
			a := nativeQueueAdapter(t, "clone-catalog", t.TempDir(), f)
			got, err := a.DirectoryCatalogFromStored(t.Context(), platforms.DirectoryCatalogRequest{Port: f.Port(), ModelsOnly: true}, nil, db.SessionDefaults{}, true)
			if endpoint == "/api/model" {
				if err == nil || got != nil {
					t.Fatalf("model failure was hidden: %+v %v", got, err)
				}
			} else if err != nil || got == nil || len(got.Models.Models) != 1 || got.Models.Models[0].Model != "review" {
				t.Fatalf("models unavailable: %+v %v", got, err)
			}
			if reads := ancillaryReads.Load(); reads != 0 {
				t.Fatalf("model-only catalog made %d ancillary reads", reads)
			}
		})
	}
}

func TestStoredDirectoryCatalogPreservesCancellation(t *testing.T) {
	a := New(nil, nil, nil, ocapi.Auth{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := a.DirectoryCatalogFromStored(ctx, platforms.DirectoryCatalogRequest{Directory: "/canceled", Port: "must-not-connect"}, nil, db.SessionDefaults{}, true)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
