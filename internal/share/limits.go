package share

import (
	"context"
	"errors"
	"net/http"
)

// Limits reads the relay's current append limits. ok is false for relays
// that predate the limits endpoint.
func (c RelayClient) Limits(ctx context.Context) (limits RelayAllocation, ok bool, err error) {
	resp, err := c.do(ctx, "reading limits for", http.MethodGet, "/s/limits", "", nil, http.StatusOK)
	if err != nil {
		var re *RelayError
		if errors.As(err, &re) && (re.Status == http.StatusNotFound || re.Status == http.StatusMethodNotAllowed) {
			return RelayAllocation{}, false, nil
		}
		return RelayAllocation{}, false, err
	}
	if err := decodeBody(resp, 4096, &limits); err != nil {
		return RelayAllocation{}, false, err
	}
	return limits, true, nil
}

// ChunkSizeRejected identifies the relay's pre-write chunk-size rejection,
// not a transport failure, intermediate 413, or exhausted share quota.
func ChunkSizeRejected(err error) bool {
	var re *RelayError
	return errors.As(err, &re) && re.Status == http.StatusRequestEntityTooLarge && re.Message == "chunk too large"
}
