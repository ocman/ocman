package testutil

import (
	"testing"
)

func TestShortTempRoot(t *testing.T) {
	for _, tc := range []struct{ tmp, want string }{
		{"/tmp", "/tmp"},
		{"/tmp/ram/", "/tmp/ram"},
		{"/private/tmp", "/private/tmp"},
		{"/var/folders/fw/6n6_9w296qx5qpg6brcjxfmr0000gn/T/", "/tmp"},
	} {
		if got := shortTempRoot(tc.tmp); got != tc.want {
			t.Errorf("shortTempRoot(%q) = %q, want %q", tc.tmp, got, tc.want)
		}
	}
}
