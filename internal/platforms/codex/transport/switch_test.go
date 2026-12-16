package codextransport

import "testing"

func TestSwitchWaitsForCodexTurn(t *testing.T) {
	caps := (&Platform{}).Capabilities().Handoff
	if !caps.QueueSwitch || caps.InterruptRestart {
		t.Fatal("a session-wide abort cannot target the confirmed Codex turn")
	}
}
