package grok

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	acp "github.com/coder/acp-go-sdk"
)

const (
	codeAuthRequired = -32000
	codeRateLimited  = -32003
	maxReasonBytes   = 300
)

// failure tells the user why a turn failed. An error can quote the prompt, so
// only Grok's own usage limit message is passed on.
func failure(err error) string {
	var rpc *acp.RequestError
	if !errors.As(err, &rpc) {
		return "Grok could not finish this turn."
	}
	switch rpc.Code {
	case codeAuthRequired:
		return "Grok is not signed in. Run grok login on the machine running Ocman."
	case codeRateLimited:
		if reason := usageLimit(rpc.Data); reason != "" {
			return reason
		}
		return "Grok's rate limit was reached. Try again later."
	}
	return fmt.Sprintf("Grok could not finish this turn (error %d).", rpc.Code)
}

func usageLimit(raw json.RawMessage) string {
	var data struct {
		Message string `json:"message"`
		Failure string `json:"failure"`
	}
	if json.Unmarshal(raw, &data) != nil || data.Failure != "usage_pricing_required" ||
		len(data.Message) > maxReasonBytes || strings.ContainsFunc(data.Message, unicode.IsControl) {
		return ""
	}
	// Grok joins the reason and the advice as "reason.: advice".
	return strings.TrimSpace(strings.ReplaceAll(data.Message, ".: ", ". "))
}
