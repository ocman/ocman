package remote

import (
	"context"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ownerReplyDomain = "ocman.remote"
	ownerReplyReason = "OWNER_REPLY"
)

// ownerReplyInterceptor tags Unavailable replies this owner produced. gRPC
// uses the same code for a lost transport, so without the tag the hub could
// not tell a stopped agent from a stopped machine.
func ownerReplyInterceptor(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	resp, err := next(ctx, req)
	if status.Code(err) != codes.Unavailable {
		return resp, err
	}
	tagged, detailErr := status.Convert(err).WithDetails(&errdetails.ErrorInfo{Domain: ownerReplyDomain, Reason: ownerReplyReason})
	if detailErr != nil {
		return resp, err
	}
	return resp, tagged.Err()
}

// ownerReplied reports whether err proves the owner answered the RPC. Untagged
// Unavailable (transport loss or an older owner) and errors without a gRPC
// status prove nothing.
func ownerReplied(err error) bool {
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	if st.Code() != codes.Unavailable {
		return true
	}
	for _, detail := range st.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Domain == ownerReplyDomain && info.Reason == ownerReplyReason {
			return true
		}
	}
	return false
}

// noteReadError updates health after a failed read whose caller did not give
// up. Only transport loss takes the machine offline; WaitForDrop's ping
// decides everything else.
func (c *RemoteConn) noteReadError(err error) {
	if ownerReplied(err) {
		c.noteOwnerError()
		return
	}
	c.markOffline()
}

// noteOwnerError records contact with an owner that answered with an error.
// Unlike markSeen it never restores health: the reply may predate the ping
// loop's decision to drop the owner.
func (c *RemoteConn) noteOwnerError() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.health == HealthConnected {
		c.lastSeen = time.Now()
	}
}
