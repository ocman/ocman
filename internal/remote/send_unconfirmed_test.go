package remote

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/platforms"
)

// The hub must know whether the owner may have delivered a message, both when
// the owner says so and when its answer never arrives.
func TestSendMessageErrorMarksUnconfirmedDelivery(t *testing.T) {
	owner := func(err error) error {
		_, tagged := ownerReplyInterceptor(t.Context(), nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { return nil, svcErr(err) })
		return tagged
	}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"owner lost the agent's reply": {owner(fmt.Errorf("%w: %w", platforms.ErrDeliveryUnconfirmed, platforms.ErrPlatformUnreachable)), true},
		"transport lost":               {status.Error(codes.Unavailable, "connection closed"), true},
		"hub deadline":                 {status.Error(codes.DeadlineExceeded, "deadline"), true},
		"agent stopped":                {owner(platforms.ErrPlatformUnreachable), false},
		"unknown session":              {owner(platforms.ErrNotFound), false},
		"never sent":                   {platforms.ErrRemoteOffline, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := errors.Is(sendMessageError(remotePlatformError(tc.err)), platforms.ErrDeliveryUnconfirmed); got != tc.want {
				t.Fatalf("unconfirmed = %v, want %v", got, tc.want)
			}
		})
	}
}
