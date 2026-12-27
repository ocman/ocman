package pluginmanifest

import (
	"strings"
	"testing"

	plugins "github.com/ocman/ocman/sdk/protocol"
)

const valid = `schema: 1
id: org.example.notes
name: Notes
description: Keep notes beside sessions.
executable: ocman-plugin-notes
grants: [ui.app]
platforms: [darwin/arm64, linux/amd64]
homepage: https://example.org/notes
license: MIT
icon: journal-text
keywords: [notes, writing]
futureField: ignored
build:
  command: [make, build]
  requires: [go, pnpm]
`

func TestParse(t *testing.T) {
	m, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "org.example.notes" || m.Build.Output != "ocman-plugin-notes" || len(m.Build.Requires) != 2 {
		t.Fatalf("manifest = %+v", m)
	}
	if !m.Supports("linux/amd64") || m.Supports("linux/arm64") || !(Manifest{}).Supports("linux/arm64") {
		t.Fatal("platform support")
	}
}

func TestParseRejects(t *testing.T) {
	for _, tt := range []struct{ name, old, new, want string }{
		{"yaml", "schema: 1", "schema: [", "not valid YAML"},
		{"no schema", "schema: 1", "", "schema must be 1"},
		{"newer schema", "schema: 1", "schema: 2", "newer ocman"},
		{"id", "id: org.example.notes", "id: ../x", "id is"},
		{"name", "name: Notes", "name: ''", "name must"},
		{"description", "description: Keep notes beside sessions.", `description: "a\nb"`, "description must"},
		{"executable", "executable: ocman-plugin-notes", "executable: ../ocman-plugin-notes", "executable must"},
		{"grants", "[ui.app]", "[ui.app, ui.app]", "grants"},
		{"platforms", "darwin/arm64", "darwin", "platforms"},
		{"homepage", "https://example.org", "javascript://example.org", "homepage"},
		{"license", "license: MIT", `license: "a\tb"`, "license"},
		{"icon", "journal-text", "../x", "icon"},
		{"keywords", "[notes, writing]", "['']", "keywords"},
		{"command", "command: [make, build]", "command: []", "build.command"},
		{"output", "command: [make, build]", "command: [make]\n  output: ../x", "build.output"},
		{"requires", "[go, pnpm]", "[/bin/go]", "build.requires"},
		{"size", "futureField: ignored", "futureField: " + strings.Repeat("x", MaxBytes), "larger"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(strings.Replace(valid, tt.old, tt.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

// The manifest and the executable must agree on what a plugin ID is, or a
// reviewed build could never be installed.
func TestPluginIDMatchesTheRuntime(t *testing.T) {
	long := "org." + strings.Repeat("a", 249)
	for id, want := range map[string]bool{
		"org.example.notes": true, "org.example-2.notes": true, long: true,
		long + "a": false, "notes": false, "Org.example.notes": false, "org.example_notes": false, "org..notes": false,
	} {
		_, err := Parse([]byte(strings.Replace(valid, "id: org.example.notes", "id: "+id, 1)))
		description := plugins.Description{ID: id, Name: "Notes", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1}
		if runtime := description.Validate(); (err == nil) != want || (runtime == nil) != want {
			t.Errorf("%.40s: manifest %v, runtime %v, want valid = %v", id, err, runtime, want)
		}
	}
}
