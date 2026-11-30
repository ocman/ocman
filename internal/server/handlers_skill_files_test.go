package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type sessionSkillPlatform struct {
	fakePlatform
	skillPath string
}

func (p *sessionSkillPlatform) SlashCommands(context.Context, string) ([]platforms.SlashCommandEntry, error) {
	return []platforms.SlashCommandEntry{{Name: "review-pr", Source: "skill", HasSkillFiles: true, SkillPath: p.skillPath}}, nil
}

func TestSessionSkillFilesRoute(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	skill := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(skill, []byte("Review instructions"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg.Register(&sessionSkillPlatform{fakePlatform: fakePlatform{PlatformID: "test"}, skillPath: skill})
	for _, tc := range []struct {
		query  string
		status int
		body   string
	}{
		{"?platform=test&name=review-pr", http.StatusOK, `"files":["SKILL.md"]`},
		{"?platform=test&name=review-pr&path=SKILL.md", http.StatusOK, `"content":"Review instructions"`},
		{"?platform=test", http.StatusBadRequest, "skill name is required"},
		{"?platform=test&name=missing", http.StatusNotFound, "no longer available"},
		{"?platform=r-offline:test&name=review-pr", http.StatusServiceUnavailable, "remote_not_connected"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			serveRoutes(t, srv, w, httptest.NewRequest(http.MethodGet, "/api/session/s1/skill-files"+tc.query, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || strings.Contains(w.Body.String(), skill) {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
