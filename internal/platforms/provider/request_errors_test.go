package provider

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestOnlyExplicitOwnershipRejectionsAllowRecovery(t *testing.T) {
	for _, status := range []int{http.StatusConflict, http.StatusInternalServerError} {
		err := providerResponseError(status, providerprotocol.Error{Code: providerprotocol.CodeSessionOwnedElsewhere, Message: "owned elsewhere"})
		if errors.Is(err, platforms.ErrSessionOwnedElsewhere) != (status == http.StatusConflict) {
			t.Fatalf("status %d incorrectly classified for recovery: %v", status, err)
		}
	}
}

// Supervisors refuse a retryable send with 409 and a reason; it must reach the
// client as a busy error that keeps the reason.
func TestConflictKeepsRetryReason(t *testing.T) {
	err := providerResponseError(http.StatusConflict, providerprotocol.Error{Message: "retry shortly"})
	var busy *platforms.BusyError
	if !errors.Is(err, platforms.ErrBusy) || !errors.As(err, &busy) || busy.Message != "retry shortly" {
		t.Fatalf("409 mapped to %v, want a busy error keeping its reason", err)
	}
}
