package linkpreview

import (
	"net/http"
	"testing"
	"time"
)

func TestOpenGraphRetryAfterFormats(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"600", 10 * time.Minute}, {"-1", 0}, {"invalid", 0},
		{"9223372036854775807", 15 * time.Minute},
		{now.Add(10 * time.Minute).UTC().Format(http.TimeFormat), 10 * time.Minute},
		{now.Add(-time.Minute).UTC().Format(http.TimeFormat), 0},
	} {
		if got := publicPageRetryAfter(tc.value, now); got != tc.want {
			t.Errorf("%q = %s, want %s", tc.value, got, tc.want)
		}
	}
}
