package local

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

var _ hostsvc.ConnectionHost = (*Host)(nil)
var _ hostsvc.ConnectionStartupHost = (*Host)(nil)

func (h *Host) PendingPlatformConnections(ctx context.Context) ([]string, error) {
	if h.deps.ConnectionStore == nil || h.deps.ConnectionLifecycle.Starting == nil {
		return nil, platforms.ErrUnsupported
	}
	collection, err := h.deps.ConnectionStore.Read(ctx)
	if err != nil {
		return nil, err
	}
	pending := []string{}
	for _, c := range collection.Connections {
		if h.deps.ConnectionLifecycle.Starting(c) {
			pending = append(pending, c.ID)
		}
	}
	return pending, nil
}

func (h *Host) inspectConnection(ctx context.Context, c platformconnections.Connection) (hostsvc.ConnectionCheck, error) {
	if h.deps.ConnectionLifecycle.Inspect == nil {
		return hostsvc.ConnectionCheck{Status: "unchecked", Directory: c.Directory, Checks: []hostsvc.ConnectionCheckItem{}}, nil
	}
	check, err := h.deps.ConnectionLifecycle.Inspect(ctx, c)
	if err != nil {
		if ctx.Err() != nil {
			return hostsvc.ConnectionCheck{}, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, sql.ErrConnDone) || errors.Is(err, sql.ErrTxDone) {
			return hostsvc.ConnectionCheck{}, err
		}
		log.WithError(err).WithFields(log.Fields{"connection": c.ID, "kind": c.Kind}).Warn("host: account inspection failed")
		check = hostsvc.ConnectionCheck{Status: "error", Instructions: "Account inspection failed on the owning machine. Review its diagnostics and check again."}
	}
	switch check.Status {
	case "ready", "unchecked", "sign-in-required", "dependencies-missing", "error", hostsvc.ConnectionStarting:
	default:
		return hostsvc.ConnectionCheck{}, fmt.Errorf("invalid connection inspection status")
	}
	check.Directory = c.Directory
	if check.Checks == nil {
		check.Checks = []hostsvc.ConnectionCheckItem{}
	}
	return check, nil
}

func (h *Host) InventoryPlatformConnections(ctx context.Context) (hostsvc.ConnectionInventory, error) {
	result := hostsvc.ConnectionInventory{Connections: []hostsvc.ConnectionView{}, Platforms: []hostsvc.ConnectionPlatform{}}
	if h.deps.ConnectionStore == nil {
		return result, nil
	}
	collection, err := h.deps.ConnectionStore.Read(ctx)
	if err != nil {
		return result, err
	}
	result.Supported = collection.Initialized && h.deps.ConnectionLifecycle.Inspect != nil
	result.OnboardingComplete = collection.OnboardingComplete
	if !result.Supported {
		return result, nil
	}
	for kind, configuration := range h.deps.ConnectionConfigurations {
		label := configuration.Label
		if label == "" {
			label = kind
		}
		result.Platforms = append(result.Platforms, hostsvc.ConnectionPlatform{ID: kind, Label: label, ExistingDirectory: configuration.ExistingDirectory, SupportsIsolation: configuration.SeparateConfiguration, SupportsSpecific: configuration.SeparateConfiguration, IsolationNote: configuration.IsolationNote})
	}
	sort.Slice(result.Platforms, func(i, j int) bool { return result.Platforms[i].ID < result.Platforms[j].ID })
	for _, c := range collection.Connections {
		check, err := h.inspectConnection(ctx, c)
		if err != nil {
			return result, err
		}
		result.Connections = append(result.Connections, hostsvc.ConnectionView{ID: c.ID, Kind: c.Kind, Name: c.Name, Configuration: c.Configuration, Directory: c.Directory, Enabled: c.Enabled, IsDefault: c.ID == collection.DefaultID, Status: check.Status, Account: check.Account})
	}
	return result, nil
}

func (h *Host) CheckPlatformConnection(ctx context.Context, req hostsvc.ConnectionCheckRequest) (hostsvc.ConnectionCheck, error) {
	if h.deps.ConnectionStore == nil {
		return hostsvc.ConnectionCheck{}, platforms.ErrUnsupported
	}
	if req.ID != "" {
		c, err := h.deps.ConnectionStore.Get(ctx, req.ID)
		if err != nil {
			return hostsvc.ConnectionCheck{}, err
		}
		if c.Removed {
			return hostsvc.ConnectionCheck{}, platformconnections.ErrUnavailable
		}
		if h.deps.ConnectionLifecycle.Recheck != nil {
			h.deps.ConnectionLifecycle.Recheck(c)
		}
		return h.inspectConnection(ctx, c)
	}
	if req.Configuration == "specific" {
		return h.checkSpecificConfiguration(ctx, req)
	}
	if req.Directory != "" {
		configuration, ok := h.deps.ConnectionConfigurations[req.Kind]
		if !ok || req.Configuration != "existing" || filepath.Clean(req.Directory) != configuration.ExistingDirectory {
			return hostsvc.ConnectionCheck{}, platformconnections.ErrInvalid
		}
	}
	r, err := h.PreparePlatformConnection(ctx, hostsvc.ConnectionSetupRequest{Kind: req.Kind, Configuration: req.Configuration, ReservationID: req.ReservationID})
	return h.inspectReservation(ctx, r, err)
}

// A user-selected folder is an existing configuration, never an Ocman-created
// directory. Check it on the owner and bind retries to the exact same folder.
func (h *Host) checkSpecificConfiguration(ctx context.Context, req hostsvc.ConnectionCheckRequest) (hostsvc.ConnectionCheck, error) {
	if !h.deps.ConnectionConfigurations[req.Kind].SeparateConfiguration {
		return hostsvc.ConnectionCheck{}, platformconnections.ErrInvalid
	}
	dir, err := strictRuntimeRoot(req.Directory)
	if err != nil || dir == filepath.Dir(dir) {
		return hostsvc.ConnectionCheck{}, platformconnections.ErrInvalid
	}
	if req.ReservationID == "" {
		r, err := h.deps.ConnectionStore.ReserveWithPolicy(ctx, req.Kind, "existing", dir, true, false)
		return h.inspectReservation(ctx, r, err)
	}
	r, err := h.PreparePlatformConnection(ctx, hostsvc.ConnectionSetupRequest{Kind: req.Kind, Configuration: "existing", ReservationID: req.ReservationID})
	if err == nil && (!r.Specific || r.Directory != dir) {
		return hostsvc.ConnectionCheck{}, platformconnections.ErrInvalid
	}
	return h.inspectReservation(ctx, r, err)
}

func (h *Host) inspectReservation(ctx context.Context, r platformconnections.Reservation, err error) (hostsvc.ConnectionCheck, error) {
	if err != nil {
		return hostsvc.ConnectionCheck{ReservationID: r.ID}, err
	}
	check, err := h.inspectConnection(ctx, platformconnections.Connection{ID: r.ConnectionID, Kind: r.Kind, Configuration: r.Configuration, Directory: r.Directory, DefaultLogin: r.DefaultLogin})
	check.ReservationID = r.ID
	return check, err
}

func (h *Host) UpdatePlatformConnection(ctx context.Context, req hostsvc.ConnectionUpdate) error {
	if h.deps.ConnectionStore == nil {
		return platforms.ErrUnsupported
	}
	c, err := h.deps.ConnectionStore.Get(ctx, req.ID)
	if err != nil {
		return err
	}
	if c.Removed {
		return platformconnections.ErrUnavailable
	}
	// One mutation per request avoids partially applied multi-field updates.
	count := 0
	if req.Name != nil {
		count++
	}
	if req.Enabled != nil {
		count++
	}
	if req.Default {
		count++
	}
	if count != 1 {
		return platformconnections.ErrInvalid
	}
	if req.Default {
		check, err := h.inspectConnection(ctx, c)
		if err != nil {
			return err
		}
		if check.Status != "ready" {
			return platformconnections.ErrUnavailable
		}
		return h.deps.ConnectionStore.SetDefault(ctx, c.ID)
	}
	if req.Name != nil {
		return h.deps.ConnectionStore.Rename(ctx, c.ID, *req.Name)
	}
	if !*req.Enabled {
		if !c.Enabled {
			return nil
		}
		if h.deps.ConnectionLifecycle.Detach == nil {
			return platforms.ErrUnsupported
		}
		return h.deps.ConnectionLifecycle.Detach(ctx, c, func() error { return h.deps.ConnectionStore.SetEnabled(ctx, c.ID, false) })
	}
	if err := h.deps.ConnectionStore.SetEnabled(ctx, c.ID, *req.Enabled); err != nil {
		return err
	}
	if *req.Enabled && h.deps.ConnectionLifecycle.Activate != nil {
		c.Enabled = true
		return h.deps.ConnectionLifecycle.Activate(ctx, c)
	}
	return nil
}

func (h *Host) RemovePlatformConnection(ctx context.Context, id string) error {
	if h.deps.ConnectionStore == nil || h.deps.ConnectionLifecycle.Detach == nil {
		return platforms.ErrUnsupported
	}
	c, err := h.deps.ConnectionStore.Get(ctx, id)
	if err != nil {
		return err
	}
	if c.Removed {
		return nil
	}
	return h.deps.ConnectionLifecycle.Detach(ctx, c, func() error { return h.deps.ConnectionStore.Remove(ctx, c.ID) })
}

// PlatformOnboardingRequired avoids native account probes on every page load.
func (h *Host) PlatformOnboardingRequired(ctx context.Context) (bool, error) {
	if h.deps.ConnectionStore == nil || h.deps.ConnectionLifecycle.Inspect == nil {
		return false, nil
	}
	collection, err := h.deps.ConnectionStore.Read(ctx)
	return collection.Initialized && !collection.OnboardingComplete, err
}

func (h *Host) CompletePlatformConnectionOnboarding(ctx context.Context) error {
	return h.CompleteOnboardingWithArchive(ctx, 0)
}

func (h *Host) CompleteOnboardingWithArchive(ctx context.Context, cutoff int64) error {
	if h.deps.ConnectionStore == nil {
		return platforms.ErrUnsupported
	}
	c, err := h.deps.ConnectionStore.Default(ctx)
	if errors.Is(err, platformconnections.ErrNotFound) {
		return platformconnections.ErrUnavailable
	}
	if err != nil {
		return err
	}
	check, err := h.inspectConnection(ctx, c)
	if err != nil {
		return err
	}
	if check.Status != "ready" {
		return platformconnections.ErrUnavailable
	}
	return h.deps.ConnectionStore.CompleteOnboardingWithArchive(ctx, c.ID, cutoff)
}
