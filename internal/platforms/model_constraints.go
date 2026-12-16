package platforms

import (
	"fmt"
	"strings"
)

// ValidateNativeModel checks the deterministic constraints a platform puts on
// a plain provider/model. Claude Code sends the model alone, so another
// provider's model would silently run as an unrelated Claude model.
func ValidateNativeModel(kind ID, model string) error {
	if kind.Base() != "claudecode" || model == "" {
		return nil
	}
	provider, name, found := strings.Cut(model, "/")
	if !found {
		return nil
	}
	if provider != "anthropic" || name == "" {
		return fmt.Errorf("model %q is not usable on %s", model, DisplayName(kind.Base()))
	}
	return nil
}
