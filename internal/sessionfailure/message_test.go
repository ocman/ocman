package sessionfailure

import "testing"

func TestFromMessage(t *testing.T) {
	for _, tt := range []struct {
		data, reason string
		aborted      bool
	}{
		{`{"error":{"name":"APIError","data":{"message":"Key rejected: sk-abcdefghijklmnop"}}}`, "Key rejected: [redacted]", false},
		{`{"error":{"message":"bad OPENAI_API_KEY=abc123"}}`, "bad [redacted]", false},
		{`{"error":{"message":"bad github_pat_11ABCDEFGHIJKL"}}`, "bad [redacted]", false},
		{`{"error":{"message":"bad client_secret=abc123"}}`, "bad [redacted]", false},
		{`{"error":{"message":"out of credits\nstack"}}`, "out of credits", false},
		{`{"error":{"name":"APIError"}}`, Unexplained, false},
		{`{"role":"assistant"}`, "", false},
		{`{"error":{"message":"bad AIzaSyA1234567890abcdefghijk"}}`, "bad [redacted]", false},
		{`{"error":{"message":"bad xoxb-1234567890-abc"}}`, "bad [redacted]", false},
		{`{"error":{"message":"role AKIAIOSFODNN7EXAMPLE denied"}}`, "role [redacted] denied", false},
		{`{"error":true}`, "", false},
		{`{"error":{"name":"MessageAbortedError","data":{"message":"Interrupted"}}}`, "Interrupted", true},
		{`{"error":{"name":"AbortError"}}`, "", true},
		{`{"error":{"name":"aborted"}}`, "", true},
	} {
		if reason, aborted := FromMessage([]byte(tt.data)); reason != tt.reason || aborted != tt.aborted {
			t.Errorf("FromMessage(%s) = %q %v, want %q %v", tt.data, reason, aborted, tt.reason, tt.aborted)
		}
	}
}
