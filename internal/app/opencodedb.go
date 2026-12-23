package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/server"
)

// openOpenCodeDB opens the OpenCode database. A missing file is not
// fatal: it returns a nil database and a startup issue so ocman runs as
// if opencode were omitted from -platforms. Any other error is returned.
func openOpenCodeDB(path string) (*db.DB, *server.StartupIssue, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, unavailableOpenCodeDB(path, "not found"), nil
	}
	database, err := db.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open database: %w", err)
	}
	ready, err := database.HasOpenCodeSchema(context.Background())
	if err != nil {
		database.Close()
		return nil, nil, fmt.Errorf("checking OpenCode database schema: %w", err)
	}
	if !ready {
		database.Close()
		return nil, unavailableOpenCodeDB(path, "has no OpenCode schema"), nil
	}
	return database, nil, nil
}

func unavailableOpenCodeDB(path, reason string) *server.StartupIssue {
	return &server.StartupIssue{
		ID:      server.IssueOpenCodeDBMissing,
		Message: fmt.Sprintf("OpenCode database at %s %s", path, reason),
		Hint:    "Install OpenCode and run it at least once, then restart ocman.",
	}
}
