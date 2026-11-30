package hostsvc

import (
	"context"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/platforms"
)

type SkillFilesRequest struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"` // Relative to the skill folder; empty lists files.
}

type SkillFilesResult struct {
	List *git.FileList    `json:"list,omitempty"`
	File *git.FileContent `json:"file,omitempty"`
}

// SkillFilesReader routes the session-scoped request to a remote owner, where
// the catalog lookup and filesystem access both happen.
type SkillFilesReader interface {
	SkillFiles(context.Context, string, SkillFilesRequest) (*SkillFilesResult, error)
}

type SkillFileHost interface {
	BrowseSkillFiles(ctx context.Context, skillPath, relativePath string) (*SkillFilesResult, error)
}

func BrowseSessionSkill(ctx context.Context, host Host, p platforms.Platform, id string, req SkillFilesRequest) (*SkillFilesResult, error) {
	h, ok := host.(SkillFileHost)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	commands, err := p.SlashCommands(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, cmd := range commands {
		if cmd.Name == req.Name && cmd.Source == "skill" && cmd.HasSkillFiles {
			return h.BrowseSkillFiles(ctx, cmd.SkillPath, req.Path)
		}
	}
	return nil, platforms.ErrNotFound
}
