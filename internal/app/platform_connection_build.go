package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platformsettings"
	"github.com/ocman/ocman/internal/server"
	log "github.com/sirupsen/logrus"
)

func knownPlatformNames() []string {
	var names []string
	for _, option := range platformsettings.Options() {
		names = append(names, option.ID)
	}
	return names
}

func selectedPlatforms(value string) (map[string]bool, error) {
	known := knownPlatformNames()
	enabled := map[string]bool{}
	for _, name := range strings.Split(value, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !slices.Contains(known, name) {
			return nil, fmt.Errorf("unknown platform: %q (known: %s)", name, strings.Join(known, ", "))
		}
		enabled[name] = true
	}
	return enabled, nil
}

// buildCollection records each enabled connection that failed to build, so
// inspection can report why it is unbound instead of probing prerequisites.
func (f *connectionFactory) buildCollection(ctx context.Context, store *platformconnections.Store) ([]platforms.Integration, []platforms.ID, error) {
	collection, err := store.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	f.buildErrors = map[string]error{}
	var integrations []platforms.Integration
	var keys []platforms.ID
	for _, c := range collection.Connections {
		if !c.Enabled || f.blockedKinds[c.Kind] {
			continue
		}
		p, err := f.build(ctx, c)
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"connection": c.ID, "platform_type": c.Kind}).Warn("connection unavailable at startup")
			f.buildErrors[c.ID] = err
			continue
		}
		integrations = append(integrations, p)
		keys = append(keys, platforms.ID(c.ID))
	}
	return integrations, keys, nil
}

func blockedConnectionKinds(ctx context.Context, store *platformconnections.Store) (map[string]bool, []server.StartupIssue, error) {
	collection, err := store.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range collection.Connections {
		if c.Enabled && c.Kind == "opencode" {
			if issue := requireOpenCodeV2(map[string]bool{"opencode": true}); issue != nil {
				return map[string]bool{"opencode": true}, []server.StartupIssue{*issue}, nil
			}
			break
		}
	}
	return nil, nil, nil
}
