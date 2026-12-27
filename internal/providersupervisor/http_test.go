package providersupervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestRepliesReply(t *testing.T) {
	for _, tc := range []struct {
		name   string
		value  any
		err    error
		status int
		code   string
	}{
		{"value", map[string]int{"n": 1}, nil, http.StatusOK, ""},
		{"empty", nil, nil, http.StatusNoContent, ""},
		{"owned elsewhere", nil, &platforms.BusyError{Message: "owned", Cause: platforms.ErrSessionOwnedElsewhere}, http.StatusConflict, providerprotocol.CodeSessionOwnedElsewhere},
		{"creation rejected", nil, errors.Join(platforms.ErrCreationRejected, WithStatus(http.StatusBadRequest, errors.New("bad"))), http.StatusBadRequest, providerprotocol.CodeCreationRejected},
		{"reply unrecorded", nil, WithStatus(http.StatusServiceUnavailable, fmt.Errorf("%w: spool", platforms.ErrReplyUnrecorded)), http.StatusServiceUnavailable, providerprotocol.CodeReplyUnrecorded},
		{"oversized", nil, fmt.Errorf("recording the answer: %w", errOversized), http.StatusRequestEntityTooLarge, ""},
		{"plain", nil, errors.New("boom"), http.StatusInternalServerError, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			Replies{}.Reply(w, tc.value, tc.err)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if tc.err == nil {
				return
			}
			var wire providerprotocol.Error
			if err := json.Unmarshal(w.Body.Bytes(), &wire); err != nil || wire.Code != tc.code || wire.Message != tc.err.Error() {
				t.Fatalf("body = %s (%v)", w.Body, err)
			}
			if ct := w.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("content type = %q", ct)
			}
		})
	}
}
