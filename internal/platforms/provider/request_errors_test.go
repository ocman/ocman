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
