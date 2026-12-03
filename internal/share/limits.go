package share

import (
	"context"
	"errors"
	"net/http"
)

// RefreshLimits applies current relay limits. Older relays have no probe.
func (c RelayClient) RefreshLimits(ctx context.Context, allocation *RelayAllocation) error {
	resp, err := c.do(ctx, "reading limits for", http.MethodGet, "/s/limits", "", nil, http.StatusOK)
	if err != nil {
		var re *RelayError
		if errors.As(err, &re) && (re.Status == http.StatusNotFound || re.Status == http.StatusMethodNotAllowed) {
			return nil
		}
		return err
	}
	var limits RelayAllocation
	if err := decodeBody(resp, 4096, &limits); err != nil {
		return err
	}
	if limits.MaxChunkBytes > 0 {
		allocation.MaxChunkBytes = limits.MaxChunkBytes
	}
	if limits.MaxChunks > 0 {
		allocation.MaxChunks = limits.MaxChunks
	}
	return nil
}

// ChunkSizeRejected identifies the relay's pre-write chunk-size rejection,
// not a transport failure, intermediate 413, or exhausted share quota.
func ChunkSizeRejected(err error) bool {
	var re *RelayError
	return errors.As(err, &re) && re.Status == http.StatusRequestEntityTooLarge && re.Message == "chunk too large"
}
