package usagecollection

import (
	"crypto/hmac"
	"crypto/sha256"
	"time"

	"github.com/google/uuid"
)

// weeklyUsageID groups reports by their UTC date's Monday, not by send time.
// The secret key never leaves the installation.
func weeklyUsageID(seed string, day time.Time) string {
	day = day.UTC()
	daysSinceMonday := (int(day.Weekday()) + 6) % 7
	monday := day.AddDate(0, 0, -daysSinceMonday)
	mac := hmac.New(sha256.New, []byte(seed))
	_, _ = mac.Write([]byte(monday.Format(time.DateOnly)))
	var id uuid.UUID
	copy(id[:], mac.Sum(nil))
	// Retain the UUIDv4 wire format so existing relays accept weekly IDs.
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id.String()
}
