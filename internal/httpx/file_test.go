package httpx

import "testing"

func TestVideoContentType(t *testing.T) {
	for name, want := range map[string]string{
		"/tmp/demo.mp4":  "video/mp4",
		"clip.M4V":       "video/mp4",
		"clip.webm":      "video/webm",
		"Screen.MOV":     "video/quicktime",
		"clip.ogv":       "video/ogg",
		"chart.png":      "",
		"song.mp3":       "",
		"no-extension":   "",
		"/tmp/mp4/notes": "",
	} {
		if got := VideoContentType(name); got != want {
			t.Errorf("VideoContentType(%q) = %q, want %q", name, got, want)
		}
	}
}
