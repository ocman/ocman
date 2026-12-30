package plugin

import (
	"context"
	"encoding/json"
)

// ActivitySessionHandler is StreamingSessionHandler plus session 1.13 reports of
// the tools a streamed turn uses. Acknowledge them quickly; they are never
// retried by the host. Declaring this version also delivers failed turns, so
// completed must check SessionCompleted.Error.
func ActivitySessionHandler(completed func(context.Context, string, SessionCompleted) error, partial func(context.Context, SessionPartial) error, activity func(context.Context, SessionActivity) error) Handler {
	other := StreamingSessionHandler(completed, partial)
	return func(ctx context.Context, call Call, emit func(json.RawMessage) error) (json.RawMessage, error) {
		if call.Method != SessionActivityMethod {
			return other(ctx, call, emit)
		}
		if call.Capability != ActivitySessionCapability.Name || call.Version.Major != 1 || call.Version.Minor < ActivitySessionCapability.Version.Minor || activity == nil {
			return nil, Failure(ErrorNotFound)
		}
		var a SessionActivity
		if json.Unmarshal(call.Params, &a) != nil || a.Validate() != nil {
			return nil, Failure(ErrorInvalidArgument)
		}
		if err := activity(ctx, a); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	}
}
