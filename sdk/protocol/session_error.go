package protocol

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrorSessionCapability reports turns that ended in a provider or runtime
// failure through SessionCompleted.Error, including turns without any text.
var ErrorSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 11}}

// SessionMaxErrorBytes bounds SessionCompleted.Error.
const SessionMaxErrorBytes = 500

// LatestSessionCapability is the newest session version this SDK accepts.
// Declare the version whose behavior you handle, not this one.
var LatestSessionCapability = ReasoningSessionCapability

// SessionErrorText turns a runtime's failure message into the single bounded
// line SessionCompleted.Error accepts. It is empty when nothing readable is left.
// It does not redact: remove credentials before calling it.
func SessionErrorText(message string) string {
	message = strings.ToValidUTF8(message, "")
	message = strings.Join(strings.FieldsFunc(message, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(message) <= SessionMaxErrorBytes {
		return message
	}
	end := SessionMaxErrorBytes
	for !utf8.RuneStart(message[end]) {
		end--
	}
	return strings.TrimSpace(message[:end])
}

// SessionErrorAllowed applies the existing session grants, plus support for
// failed turns. Older plugins would reject a completion without text.
func SessionErrorAllowed(d Description, grants []string) error {
	if err := SessionAllowed(d, grants); err != nil {
		return err
	}
	if sessionVersion(d).Minor < ErrorSessionCapability.Version.Minor {
		return &WireError{Category: ErrorNotFound}
	}
	return nil
}
