package ocruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNativeRuntimeIdle(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		idle    bool
		wantErr bool
	}{
		{"no active turns", http.StatusOK, `{"data":{}}`, true, false},
		{"running turn", http.StatusOK, `{"data":{"ses_1":{"type":"running"}}}`, false, false},
		{"missing data fails closed", http.StatusOK, `{}`, false, true},
		{"invalid body fails closed", http.StatusOK, `not json`, false, true},
		{"server error fails closed", http.StatusServiceUnavailable, ``, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/session/active" {
					t.Errorf("path = %q; want the v2 active sessions route", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer api.Close()
			runtime := &NativeRuntime{httpClient: api.Client()}
			idle, err := runtime.Idle(t.Context(), &Instance{Endpoint: api.URL})
			if idle != tc.idle || (err != nil) != tc.wantErr {
				t.Fatalf("idle=%v err=%v; want idle=%v err=%v", idle, err, tc.idle, tc.wantErr)
			}
		})
	}
}

func TestNativeRuntimeIdleRequestErrors(t *testing.T) {
	runtime := &NativeRuntime{httpClient: http.DefaultClient}
	for _, inst := range []*Instance{nil, {}} {
		if idle, err := runtime.Idle(t.Context(), inst); idle || err == nil {
			t.Fatalf("Idle(%+v) = %v, %v; want an error", inst, idle, err)
		}
	}
	if idle, err := runtime.Idle(t.Context(), &Instance{Endpoint: "http://["}); idle || err == nil {
		t.Fatalf("malformed endpoint = %v, %v; want an error", idle, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if idle, err := runtime.Idle(ctx, &Instance{Endpoint: "http://127.0.0.1:1"}); idle || err == nil {
		t.Fatalf("cancelled request = %v, %v; want an error", idle, err)
	}
}
