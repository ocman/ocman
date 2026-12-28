package platforms

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"
)

func TestCheckDelivery(t *testing.T) {
	request := func(op string, cause error) error {
		return fmt.Errorf("%w: %w", ErrPlatformUnreachable, &url.Error{Op: op, URL: "http://x", Err: cause})
	}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"delivered":        {nil, false},
		"reply lost":       {request("Post", errors.New("EOF")), true},
		"reply timed out":  {request("Post", context.DeadlineExceeded), true},
		"write failed":     {request("Post", &net.OpError{Op: "write", Err: errors.New("broken pipe")}), true},
		"connect refused":  {request("Post", &net.OpError{Op: "dial", Err: errors.New("refused")}), false},
		"read before send": {request("Get", errors.New("EOF")), false},
		"login refused":    {request("Post", ErrPlatformUnauthenticated), false},
		"platform refused": {&UpstreamError{Status: 400}, false},
		"not running":      {ErrPlatformUnreachable, false},
		"already marked":   {ErrDeliveryUnconfirmed, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckDelivery(tc.err)
			if errors.Is(got, ErrDeliveryUnconfirmed) != tc.want || !errors.Is(got, tc.err) {
				t.Fatalf("got %v, want unconfirmed %v", got, tc.want)
			}
		})
	}
}
