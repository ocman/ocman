// Package pluginmanifest reads ocman-plugin.yaml, the file a plugin
// repository keeps in its root. It describes a plugin without running it, so
// ocman can review an installation, and a catalog can list the plugin, before
// any plugin code executes.
package pluginmanifest

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	plugins "github.com/ocman/ocman/sdk/protocol"
)

const (
	// Filename is the manifest's path in a plugin repository.
	Filename = "ocman-plugin.yaml"
	// MaxBytes bounds a manifest before it is parsed.
	MaxBytes = 64 << 10
	// Schema is the newest manifest schema this build understands.
	Schema = 1
)

var (
	grantPattern      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]{0,127}$`)
	executablePattern = regexp.MustCompile(`^ocman-plugin-[a-z0-9][a-z0-9_-]{0,63}$`)
	platformPattern   = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+$`)
	iconPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	toolPattern       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,63}$`)
)

// Manifest is the parsed ocman-plugin.yaml. Unknown fields are ignored so an
// older ocman can read a manifest with additions; Schema changes when an old
// reader would misunderstand it.
type Manifest struct {
	Schema      int    `yaml:"schema" json:"schema"`
	ID          string `yaml:"id" json:"id"`
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description"`
	// Executable names the installed file, and prefixes release assets.
	Executable string `yaml:"executable" json:"executable"`
	// Grants lists every grant the plugin may request. A binary that asks for
	// more than its manifest disclosed is not installed.
	Grants []string `yaml:"grants" json:"grants"`
	// Platforms restricts the plugin to these os/arch pairs; empty means any.
	Platforms []string `yaml:"platforms" json:"platforms,omitempty"`
	// Build makes the executable from a checkout; nil means releases only.
	Build *Build `yaml:"build" json:"build,omitempty"`

	Homepage string   `yaml:"homepage" json:"homepage,omitempty"`
	License  string   `yaml:"license" json:"license,omitempty"`
	Icon     string   `yaml:"icon" json:"icon,omitempty"`
	Keywords []string `yaml:"keywords" json:"keywords,omitempty"`
}

// Build is run in the root of a checkout, without a shell.
type Build struct {
	Command []string `yaml:"command" json:"command"`
	// Output is the built executable, relative to the root. It defaults to
	// the manifest's executable name.
	Output string `yaml:"output" json:"output"`
	// Requires lists tools that must be on PATH.
	Requires []string `yaml:"requires" json:"requires,omitempty"`
}

// Parse decodes and validates a manifest. Its errors name the faulty field and
// are safe to show.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	if len(data) > MaxBytes {
		return m, fmt.Errorf("%s is larger than %d KiB", Filename, MaxBytes>>10)
	}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("%s is not valid YAML", Filename)
	}
	if m.Build != nil && m.Build.Output == "" {
		m.Build.Output = m.Executable
	}
	if err := m.validate(); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", Filename, err)
	}
	return m, nil
}

func (m Manifest) validate() error {
	switch {
	case m.Schema < 1:
		return errors.New("schema must be 1")
	case m.Schema > Schema:
		return fmt.Errorf("schema %d needs a newer ocman", m.Schema)
	case !plugins.ValidPluginID(m.ID):
		return errors.New("id is missing or invalid")
	case !text(m.Name, 100, true):
		return errors.New("name must be one line of at most 100 characters")
	case !text(m.Description, 500, true):
		return errors.New("description must be one line of at most 500 characters")
	case !executablePattern.MatchString(m.Executable):
		return errors.New("executable must look like ocman-plugin-name")
	case !text(m.License, 100, false):
		return errors.New("license must be one line of at most 100 characters")
	case m.Icon != "" && !iconPattern.MatchString(m.Icon):
		return errors.New("icon must be a Bootstrap icon name")
	case m.Homepage != "" && !webURL(m.Homepage):
		return errors.New("homepage must be an https URL")
	case !all(m.Grants, grantPattern.MatchString):
		return errors.New("grants contains an invalid or repeated name")
	case !all(m.Platforms, platformPattern.MatchString):
		return errors.New("platforms must list os/arch pairs such as linux/amd64")
	case !all(m.Keywords, func(k string) bool { return text(k, 50, true) }):
		return errors.New("keywords contains an invalid or repeated word")
	}
	if b := m.Build; b != nil {
		switch {
		case len(b.Command) == 0 || len(b.Command) > 32 || b.Command[0] == "" ||
			slices.ContainsFunc(b.Command, func(arg string) bool { return !text(arg, 500, false) }):
			return errors.New("build.command must list a program and its arguments")
		case !filepath.IsLocal(b.Output) || !text(b.Output, 500, true):
			return errors.New("build.output must be a path inside the repository")
		case !all(b.Requires, toolPattern.MatchString):
			return errors.New("build.requires contains an invalid or repeated tool")
		}
	}
	return nil
}

// Supports reports whether the plugin runs on an os/arch pair.
func (m Manifest) Supports(platform string) bool {
	return len(m.Platforms) == 0 || slices.Contains(m.Platforms, platform)
}

func webURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// text accepts one bounded line without control characters.
func text(s string, limit int, required bool) bool {
	return len([]rune(s)) <= limit && (!required || strings.TrimSpace(s) != "") &&
		!strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

func all(values []string, valid func(string) bool) bool {
	if len(values) > 64 {
		return false
	}
	for i, value := range values {
		if !valid(value) || slices.Contains(values[:i], value) {
			return false
		}
	}
	return true
}
