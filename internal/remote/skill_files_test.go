package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

type skillCatalogPlatform struct {
	platformtest.Fake
	commands []platforms.SlashCommandEntry
}

func (p *skillCatalogPlatform) SlashCommands(context.Context, string) ([]platforms.SlashCommandEntry, error) {
	return p.commands, nil
}

func TestRemoteSkillFilesUseOwnerCatalog(t *testing.T) {
	skill := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(skill, []byte("owner skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := platforms.NewRegistry()
	reg.Register(&skillCatalogPlatform{Fake: platformtest.Fake{PlatformID: "test"}, commands: []platforms.SlashCommandEntry{
		{Name: "review", Source: "skill", HasSkillFiles: true, SkillPath: skill},
		{Name: "ordinary", Source: "command", HasSkillFiles: true, SkillPath: skill},
	}})
	conn := startTestServer(t, "tok", NewServer(reg, &local.Host{}, "rid", "v"))
	p := newRemotePlatform(&RemoteConn{client: pb.NewOcmanClient(conn), remoteID: "rid"}, "test", func() string { return "Owner" })
	catalog, err := p.SlashCommands(t.Context(), "s1")
	if err != nil || len(catalog) != 2 || !catalog[0].HasSkillFiles || catalog[0].SkillPath != "" {
		t.Fatalf("public catalog = %+v, %v", catalog, err)
	}
	list, err := p.SkillFiles(t.Context(), "s1", hostsvc.SkillFilesRequest{Name: "review"})
	if err != nil || list.List == nil || len(list.List.Files) != 1 || list.List.Files[0] != "SKILL.md" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	file, err := p.SkillFiles(t.Context(), "s1", hostsvc.SkillFilesRequest{Name: "review", Path: "SKILL.md"})
	if err != nil || file.File == nil || file.File.Content != "owner skill" {
		t.Fatalf("file = %+v, %v", file, err)
	}
	for _, req := range []hostsvc.SkillFilesRequest{
		{Name: "ordinary"}, {Name: skill}, {Name: "review", Path: skill},
	} {
		if _, err := p.SkillFiles(t.Context(), "s1", req); !errors.Is(err, platforms.ErrNotFound) {
			t.Fatalf("request %+v: got %v, want not found", req, err)
		}
	}
}
