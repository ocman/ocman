package junie

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
)

const (
	codeAuthRequired = -32000
	maxReasonBytes   = 500
	signInMessage    = "Junie is not signed in. Run junie on the machine running Ocman and sign in there."
)

var errSignedOut = errors.New("not signed in to Junie; run junie on the machine running Ocman and sign in there")

func signedOut(err error) bool {
	var rpc *acp.RequestError
	return errors.As(err, &rpc) && rpc.Code == codeAuthRequired
}

// failure tells the user why a turn failed. Junie shows the reason of a turn it
// stopped as its last message, but does not store it. The text of any other
// error is left out, because it can quote the prompt.
func failure(err error) string {
	var stopped *acpbackend.StoppedError
	var rpc *acp.RequestError
	switch {
	case errors.As(err, &stopped) && reason(stopped.Message) != "":
		return reason(stopped.Message)
	case signedOut(err):
		return signInMessage
	case errors.As(err, &rpc):
		return fmt.Sprintf("Junie could not finish this turn (error %d).", rpc.Code)
	}
	return "Junie could not finish this turn."
}

// reason makes one bounded line of text.
func reason(text string) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if len(text) <= maxReasonBytes {
		return text
	}
	cut := maxReasonBytes
	for !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
