package share

import (
	"errors"
	"net/http"
)

// ChunkSizeRejected identifies the relay's pre-write chunk-size rejection,
// not a transport failure, intermediate 413, or exhausted share quota.
func ChunkSizeRejected(err error) bool {
	var re *RelayError
	return errors.As(err, &re) && re.Status == http.StatusRequestEntityTooLarge && re.Message == "chunk too large"
}
