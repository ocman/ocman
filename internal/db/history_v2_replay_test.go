package db

import (
	"encoding/json"
	"testing"
)

func TestConvertV2HistoryMessage(t *testing.T) {
	message, supported, err := convertV2HistoryMessage("session", "message", "user", json.RawMessage(`{"text":"offline prompt","time":{"created":7}}`))
	if err != nil || !supported || len(message.Parts) != 1 || message.Parts[0]["text"] != "offline prompt" {
		t.Fatalf("unexpected message: %+v, %t, %v", message, supported, err)
	}
	if _, _, err := convertV2HistoryMessage("session", "message", "user", nil); err == nil {
		t.Fatal("a message without a raw body was converted")
	}
}
