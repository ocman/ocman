package convevents

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/sessionfailure"
)

// TurnFailureEntries projects the same notice into live and stored history.
func TurnFailureEntries(f sessionfailure.Failure) (db.Message, db.Part) {
	id := fmt.Sprintf("ocman-failure-%x", sha256.Sum256([]byte(f.EventID)))
	data, _ := json.Marshal(struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		Name       string `json:"name,omitempty"`
		StatusCode int    `json:"statusCode,omitempty"`
	}{"turn-failure", f.Message, f.Name, f.StatusCode})
	return db.Message{ID: id, SessionID: f.SessionID, TimeCreated: f.OccurredAt, Data: json.RawMessage(`{"role":"notice"}`)},
		db.Part{ID: id + "-part", MessageID: id, SessionID: f.SessionID, TimeCreated: f.OccurredAt, Data: data}
}
