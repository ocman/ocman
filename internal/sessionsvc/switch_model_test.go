package sessionsvc

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

type namedAdapter struct {
	*platformtest.Fake
	native platforms.ID
}

func (n namedAdapter) NativeKind() platforms.ID { return n.native }

func TestValidateSwitchModel(t *testing.T) {
	reg := platforms.NewRegistry()
	claude := &platformtest.Fake{PlatformID: "claudecode"}
	named := namedAdapter{&platformtest.Fake{PlatformID: "claudecode"}, "claudecode"}
	if err := reg.RegisterConnection("cnx_work", named); err != nil {
		t.Fatal(err)
	}
	svc := New(reg, Hooks{})
	for _, tc := range []struct {
		name  string
		p     platforms.Platform
		ref   string
		valid bool
	}{
		{"native", claude, "claudecode:anthropic/opus", true},
		{"unprefixed", claude, "anthropic/opus", true},
		{"other platform", claude, "codex:openai/gpt-5", false},
		{"unusable provider", claude, "openai/gpt-5", false},
		{"named accepts native", named, "claudecode:anthropic/opus", true},
		{"named accepts own account", named, "cnx_work:anthropic/opus", true},
		{"named rejects sibling", named, "cnx_other:anthropic/opus", false},
		{"named rejects unusable", named, "cnx_work:openai/gpt-5", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.ValidateSwitchModel(tc.p, tc.ref)
			if tc.valid != (err == nil) {
				t.Fatalf("err = %v, want valid %v", err, tc.valid)
			}
			if err != nil && !errors.As(err, new(*ValidationError)) {
				t.Fatalf("err = %v, want validation error", err)
			}
		})
	}
}
