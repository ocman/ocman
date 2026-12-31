package junie

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
)

func TestFailureShowsJuniesOwnReason(t *testing.T) {
	rpc := func(code int) error {
		return fmt.Errorf("prompt: %w", &acp.RequestError{Code: code, Message: "secret prompt"})
	}
	generic := "Junie could not finish this turn."
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"stopped with a reason", "The API key was rejected. Check your account.", &acpbackend.StoppedError{Message: " The API key was rejected.\n\x1bCheck your account.\n"}},
		{"stopped silently", generic, &acpbackend.StoppedError{}},
		{"signed out", signInMessage, rpc(-32000)},
		{"unknown code", "Junie could not finish this turn (error -32603).", rpc(-32603)},
		{"not from Junie", generic, errors.New("secret prompt")},
	} {
		if got := failure(tc.err); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := failure(&acpbackend.StoppedError{Message: strings.Repeat("é", 400)}); got != strings.Repeat("é", 250)+"…" {
		t.Errorf("long reason = %d bytes", len(got))
	}
}
