package kiro

import (
	"errors"
	"fmt"
	"regexp"

	acp "github.com/coder/acp-go-sdk"
)

// errorName keeps text other than an identifier out of the conversation.
var errorName = regexp.MustCompile(`^[A-Za-z]{1,64}$`)

// failure tells the user why a turn failed. Kiro's own text can quote the
// prompt, so only the type of the error is passed on.
func failure(err error) string {
	var rpc *acp.RequestError
	if !errors.As(err, &rpc) {
		return "Kiro could not finish this turn."
	}
	switch name := errorType(err); {
	case heldElsewhere(err):
		return "This session is open in another Kiro program. Close it there and send your message again."
	case name == "SignInRequiredError":
		return "Kiro is not signed in. Run kiro-cli login on the machine running Ocman."
	case errorName.MatchString(name):
		return fmt.Sprintf("Kiro could not finish this turn (%s).", name)
	}
	return fmt.Sprintf("Kiro could not finish this turn (error %d).", rpc.Code)
}
