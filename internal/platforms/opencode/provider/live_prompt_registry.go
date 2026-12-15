package opencode

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type livePromptEntry struct {
	directory string
	prompt    platforms.LivePrompt
}

type promptSource struct {
	port       string
	generation uint64
}

type livePromptRegistry struct {
	mu           platforms.ObservationMutex
	entries      map[string]livePromptEntry
	version      map[string]uint64
	changed      map[string]uint64
	changeScope  map[string]string
	applied      map[string]uint64
	seeded       map[string]promptSource
	scopePort    map[string]string
	portGen      map[string]uint64
	haltStore    *state.DB
	haltToPublic func(context.Context, string) (string, error)
	haltToNative func(context.Context, string) (string, error)
	haltReceipts map[string]int64
	lastHalts    map[string]int64
}

func newLivePromptRegistry() *livePromptRegistry {
	return &livePromptRegistry{
		entries:     make(map[string]livePromptEntry),
		version:     make(map[string]uint64),
		changed:     make(map[string]uint64),
		changeScope: make(map[string]string),
		applied:     make(map[string]uint64),
		seeded:      make(map[string]promptSource),
		scopePort:   make(map[string]string),
		portGen:     make(map[string]uint64),
	}
}

func promptKey(kind, sessionID, requestID string) string {
	return kind + "\x00" + sessionID + "\x00" + requestID
}

func promptScope(directory, kind string) string { return directory + "\x00" + kind }
