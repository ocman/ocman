package remote

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	deliveryErrorDomain = "ocman.message-delivery"
	deliveryUnknown     = "DELIVERY_UNCONFIRMED"
)

func withDeliveryUnconfirmed(err error) error {
	st := status.Convert(err)
	tagged, detailErr := st.WithDetails(&errdetails.ErrorInfo{Domain: deliveryErrorDomain, Reason: deliveryUnknown})
	if detailErr != nil {
		return err
	}
	return tagged.Err()
}

// deliveryUnconfirmed reports a send the owner may have passed to the agent:
// the owner says so, or its answer never reached this hub. An error without a
// gRPC status never left the hub.
func deliveryUnconfirmed(err error) bool {
	st, ok := status.FromError(err)
	if !ok || err == nil {
		return false
	}
	for _, detail := range st.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Domain == deliveryErrorDomain && info.Reason == deliveryUnknown {
			return true
		}
	}
	switch st.Code() {
	case codes.DeadlineExceeded, codes.Canceled:
		return true
	case codes.Unavailable:
		return !ownerReplied(err)
	}
	return false
}
