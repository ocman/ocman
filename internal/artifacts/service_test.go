package artifacts

import "testing"

func TestArtifactMIME(t *testing.T) {
	for _, tc := range []struct{ explicit, name, head, want string }{
		{"video/x-custom", "clip.mp4", "", "video/x-custom"},
		{"", "notes.MD", "", "text/markdown; charset=utf-8"},
		{"", "screen.MOV", "", "video/quicktime"},
		{"", "clip.webm", "", "video/webm"},
		{"", "chart.png", "", "image/png"},
		{"", "blob", "\x89PNG\r\n\x1a\n", "image/png"},
	} {
		if got := artifactMIME(tc.explicit, tc.name, []byte(tc.head)); got != tc.want {
			t.Errorf("artifactMIME(%q, %q) = %q, want %q", tc.explicit, tc.name, got, tc.want)
		}
	}
}
