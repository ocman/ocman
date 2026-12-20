package autoapprove

import "context"

type expectedAutoApproveKey struct{}

// WithExpectedAutoApprove carries the client's last observed state through
// owner routing so a stale click cannot create an unintended override.
func WithExpectedAutoApprove(ctx context.Context, expected *AutoApproveState) context.Context {
	if expected == nil {
		return ctx
	}
	return context.WithValue(ctx, expectedAutoApproveKey{}, *expected)
}

func ExpectedAutoApprove(ctx context.Context) (AutoApproveState, bool) {
	state, ok := ctx.Value(expectedAutoApproveKey{}).(AutoApproveState)
	return state, ok
}
