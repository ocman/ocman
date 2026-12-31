package platforms

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
)

// ErrUnsupported is returned by Platform methods whose capability is not
// available for the concrete adapter. Handlers translate this into
// HTTP 501 Not Implemented (or gate the call behind Capabilities on
// the frontend so it never reaches the endpoint).
var ErrUnsupported = errors.New("platforms: capability not supported by this adapter")

// ErrNotFound is returned when a session or resource is not known to
// the adapter. Handlers translate this into HTTP 404.
var ErrNotFound = errors.New("platforms: not found")

// ErrHistoryUnavailable means completed conversation reads were selected but
// their validated owner-local snapshot is not ready. Never retry on a platform.
var ErrHistoryUnavailable = errors.New("platforms: conversation history unavailable")

// ErrHistorySyncing means ingestion has been requested for a known session
// whose stored conversation is not ready to display yet.
var ErrHistorySyncing = fmt.Errorf("%w: history is still syncing; retry to load this conversation", ErrHistoryUnavailable)

// ErrBusy is returned by interactive operations (SendMessage on
// platforms that can't interleave) when the target session is mid-turn and
// accepting another prompt would corrupt the conversation tree. Handlers
// translate this into HTTP 409 Conflict.
var ErrBusy = errors.New("platforms: session is currently processing a prompt")

// ErrSessionOwnedElsewhere marks a definite pre-turn ownership rejection.
// Unlike a generic busy error, it permits verified owner recovery and retry.
var ErrSessionOwnedElsewhere = errors.New("platforms: session is owned by another process")

// ErrUserMustContinue refuses an automatic message to a session that was started
// outside ocman and that the user has not continued yet. Its text is shown.
var ErrUserMustContinue = errors.New("this session was started outside ocman; only the user can continue it, by sending it a message in ocman")

// BusyError carries user-facing recovery instructions for a conflict while
// retaining ErrBusy classification and an optional underlying cause.
type BusyError struct {
	Message string
	Cause   error
}

func (e *BusyError) Error() string {
	if e.Message == "" {
		return ErrBusy.Error()
	}
	return e.Message
}

func (e *BusyError) Is(target error) bool { return target == ErrBusy }
func (e *BusyError) Unwrap() error        { return e.Cause }

// ErrPlatformUnreachable is returned when an operation needs a live
// platform process (e.g. an OpenCode instance bound to a directory)
// but none can be discovered. This is distinct from ErrNotFound —
// the session/directory is known, but nothing is listening. Handlers
// translate this into HTTP 503 Service Unavailable so the frontend
// can offer to launch the missing process (see launchOpencodeInTmux).
var ErrPlatformUnreachable = errors.New("platforms: no running instance for this location")

// ErrNotRunning is the definite form of ErrPlatformUnreachable: the owner of the
// process confirmed that it stopped, so nothing in the session can be running or
// waiting. A process that is missing or fails to answer is only unreachable.
var ErrNotRunning = fmt.Errorf("%w (nothing is running)", ErrPlatformUnreachable)

// ErrDeliveryUnconfirmed marks a send whose request left ocman but whose answer
// was lost, so the agent may be working on it. Only the user may send it again.
// Handlers translate it into HTTP 422, which the composer never replays.
var ErrDeliveryUnconfirmed = errors.New("delivery could not be confirmed. Check the conversation before sending the message again")

// CheckDelivery adds ErrDeliveryUnconfirmed to an adapter's send error when the
// request may have reached the agent: any transport failure of a write after the
// dial, except an authentication refusal, which the transport reports as one, and
// a failure that the transport knows came before the request (NotSent).
func CheckDelivery(err error) error {
	var request *url.Error
	if errors.Is(err, ErrDeliveryUnconfirmed) || errors.Is(err, ErrPlatformUnauthenticated) ||
		errors.As(err, new(interface{ NotSent() })) || !errors.As(err, &request) || request.Op == "Get" {
		return err
	}
	if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
		return err
	}
	return fmt.Errorf("%w: %w", ErrDeliveryUnconfirmed, err)
}

// ErrPlatformUnauthenticated is returned when a live platform process
// refused ocman's credentials. Adapters translate their own authentication
// failures to it; handlers answer HTTP 502 without exposing the secret.
var ErrPlatformUnauthenticated = errors.New("platforms: the platform rejected ocman's credentials")

// ErrReplyUnrecorded is returned by a prompt reply that reached the agent
// but whose event is not recorded; a supervisor from an earlier build may
// still record it. The decision took effect: callers attribute it to whoever
// sent it, not to a later observer.
var ErrReplyUnrecorded = errors.New("platforms: the agent received the reply, but it is not recorded")

// ErrSSEIdleTimeout is returned by ProxyEvents and the headless event
// watcher when no bytes have arrived from the upstream within the idle
// window (SSEIdleTimeout). It is not a fatal error — the browser's
// EventSource, or the watcher's reconnect loop, re-establishes the stream.
// Handlers should treat it the same as a clean stream end (no warning log,
// no error span).
var ErrSSEIdleTimeout = errors.New("platforms: SSE idle timeout")

// ErrMessageTooLarge is returned when a message and its inline images exceed
// what the owner accepts. Sending the same message again cannot succeed.
// Handlers translate this into HTTP 413 Content Too Large.
var ErrMessageTooLarge = errors.New("message is too large to send; remove or shrink some images and try again")

// ErrUpstreamRejected is returned when a live platform process *did*
// reach us but refused the request with a 4xx response (e.g.
// OpenCode rejecting a SendMessage with `ProviderModelNotFoundError`
// because the requested model isn't configured). It is distinct from
// the default-bucket "we couldn't reach the platform" case so that
// handlers can pass the upstream-supplied human message through to
// the UI instead of replacing it with a generic banner. Handlers
// translate this into HTTP 422 Unprocessable Entity.
//
// Adapters returning this error should wrap it in an UpstreamError
// so callers can recover the message and HTTP status.
var ErrUpstreamRejected = errors.New("platforms: upstream rejected the request")

// UpstreamError carries a human-readable message captured from a
// platform's 4xx response. `errors.Is(err, ErrUpstreamRejected)` is
// true. The Message is what the user sees; Status preserves the
// upstream HTTP status for logs.
type UpstreamError struct {
	// Status is the HTTP status returned by the upstream platform
	// (e.g. 400). Informational only — the public HTTP response is
	// always 422.
	Status int
	// Message is the human-readable error to surface to the UI.
	// May be empty if the upstream response was unparseable, in
	// which case handlers should fall back to a generic message.
	Message string
}

func (e *UpstreamError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("upstream HTTP %d", e.Status)
	}
	return fmt.Sprintf("upstream HTTP %d: %s", e.Status, e.Message)
}

// Is reports that an UpstreamError matches the ErrUpstreamRejected
// sentinel so handlers can branch via errors.Is.
func (e *UpstreamError) Is(target error) bool {
	return target == ErrUpstreamRejected
}

// IsMissing reports whether the platform definitely does not have the requested
// resource, such as a prompt that was already answered.
func IsMissing(err error) bool {
	var upstream *UpstreamError
	return errors.Is(err, ErrNotFound) || errors.As(err, &upstream) && upstream.Status == http.StatusNotFound
}
