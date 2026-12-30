package forgehttp

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/forge"
)

func TestFailureFieldsNeverCarryErrorText(t *testing.T) {
	denied := FailureFields(fmt.Errorf("SECRET: %w", &ResponseError{Status: 403}))
	known, _ := denied["error"].(error)
	if denied["cause"] != "http_status" || denied["upstream_status"] != 403 || !errors.Is(known, forge.ErrUnauthenticated) {
		t.Errorf("denied = %v", denied)
	}
	other := FailureFields(fmt.Errorf("git: %w", errors.New("https://user:SECRET@forge/x")))
	if len(other) != 2 || other["cause"] != "other" || other["cause_type"] != "*errors.errorString" {
		t.Errorf("other = %v", other)
	}
	if got := FailureFields(nil); len(got) != 0 {
		t.Errorf("nil = %v", got)
	}
}
