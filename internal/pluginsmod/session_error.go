package pluginsmod

import (
	"database/sql"
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

const unknownSessionError = "The session ended with an error."

func migratePluginSessionError(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE plugin_session_outbox ADD COLUMN error TEXT NOT NULL DEFAULT ''`)
	return err
}

// failedTurn returns why the turn that ended with messageID failed, or empty.
// A failure with no message of its own must not mark an earlier reply failed,
// so only the newest stored message counts.
func failedTurn(detail *platforms.SessionDetail, messageID string) string {
	if detail.Session.Status != db.StatusError || len(detail.Messages) == 0 {
		return ""
	}
	last := detail.Messages[len(detail.Messages)-1]
	if messageID == "" || last.ID != messageID {
		return ""
	}
	var data struct {
		Error struct {
			Name string `json:"name"`
			Data struct {
				Message string `json:"message"`
			} `json:"data"`
		} `json:"error"`
	}
	// An unfamiliar error shape still ended the turn.
	_ = json.Unmarshal(last.Data, &data)
	for _, text := range []string{data.Error.Data.Message, data.Error.Name} {
		if text = plugins.SessionErrorText(text); text != "" {
			return text
		}
	}
	return unknownSessionError
}
