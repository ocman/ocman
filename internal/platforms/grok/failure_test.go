package grok

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestFailureNamesTheReasonWithoutQuotingThePrompt(t *testing.T) {
	rpc := func(code int, data string) error {
		return fmt.Errorf("prompt: %w", &acp.RequestError{Code: code, Message: "secret prompt", Data: json.RawMessage(data)})
	}
	limited := "Grok's rate limit was reached. Try again later."
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		// Recorded from Grok 2.0.31.
		{"weekly limit", "Weekly usage limit reached. It resets in 7 days. Upgrade your plan for more weekly usage.",
			rpc(-32003, `{"message":"Weekly usage limit reached. It resets in 7 days.: Upgrade your plan for more weekly usage.","failure":"usage_pricing_required"}`)},
		{"other rate limit", limited, rpc(-32003, `{"message":"secret prompt","failure":"other"}`)},
		{"no details", limited, rpc(-32003, ``)},
		{"control characters", limited, rpc(-32003, `{"message":"bad\u001b[31m","failure":"usage_pricing_required"}`)},
		{"too long", limited, rpc(-32003, `{"message":"`+strings.Repeat("x", 301)+`","failure":"usage_pricing_required"}`)},
		{"signed out", "Grok is not signed in. Run grok login on the machine running Ocman.", rpc(-32000, `"secret prompt"`)},
		{"unknown code", "Grok could not finish this turn (error -32603).", rpc(-32603, `{"message":"secret prompt"}`)},
		{"not from Grok", "Grok could not finish this turn.", errors.New("secret prompt")},
	} {
		if got := failure(tc.err); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}
}
