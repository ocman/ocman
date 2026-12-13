package local

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
)

// machineProbe reads raw machine counters. Tests replace it; production uses
// gopsutil, which needs no cgo on Linux or macOS.
type machineProbe struct {
	hostname func() (string, error)
	info     func(context.Context) (*host.InfoStat, error)
	cpuTimes func(context.Context) (cpu.TimesStat, error)
	cores    func(context.Context) (int, error)
	memory   func(context.Context) (*mem.VirtualMemoryStat, error)
	swap     func(context.Context) (*mem.SwapMemoryStat, error)
	load     func(context.Context) (*load.AvgStat, error)
	sleep    func(context.Context, time.Duration)
}

var defaultMachineProbe = machineProbe{
	hostname: os.Hostname,
	info:     host.InfoWithContext,
	cpuTimes: func(ctx context.Context) (cpu.TimesStat, error) {
		times, err := cpu.TimesWithContext(ctx, false)
		if err != nil {
			return cpu.TimesStat{}, err
		}
		if len(times) == 0 {
			return cpu.TimesStat{}, fmt.Errorf("no CPU times")
		}
		return times[0], nil
	},
	cores:  func(ctx context.Context) (int, error) { return cpu.CountsWithContext(ctx, true) },
	memory: mem.VirtualMemoryWithContext,
	swap:   mem.SwapMemoryWithContext,
	load:   load.AvgWithContext,
	sleep: func(ctx context.Context, d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	},
}

// machineSampler turns cumulative CPU counters into a utilisation percentage
// between successive reads and caches the result briefly so concurrent
// sidebars share one sample.
type machineSampler struct {
	mu       sync.Mutex
	probe    *machineProbe
	previous cpu.TimesStat
	sampled  bool
	at       time.Time
	stats    hostsvc.MachineStats
}

const machineStatsCacheTTL = 2 * time.Second

// MachineStats reports machine-wide CPU, memory and swap usage together with
// the share used by ocman's own process tree.
func (h *Host) MachineStats(ctx context.Context) (hostsvc.MachineStats, error) {
	stats, err := h.machine.read(ctx, time.Now)
	if err != nil {
		return stats, err
	}
	if snapshot, err := h.Resources(ctx); err == nil {
		stats.Managed = &hostsvc.ManagedUsage{
			CPUPercent: snapshot.CPUPercent, MemoryBytes: snapshot.MemoryBytes, Processes: len(snapshot.Processes),
		}
	}
	return stats, nil
}

func (s *machineSampler) read(ctx context.Context, now func() time.Time) (hostsvc.MachineStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.at.IsZero() && now().Sub(s.at) < machineStatsCacheTTL {
		return s.stats, nil
	}
	probe := s.probe
	if probe == nil {
		probe = &defaultMachineProbe
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	times, err := probe.cpuTimes(ctx)
	if err != nil {
		return hostsvc.MachineStats{}, fmt.Errorf("read CPU times: %w", err)
	}
	if !s.sampled {
		// The first read has no baseline; a short second sample avoids
		// reporting the average since boot.
		s.previous, s.sampled = times, true
		probe.sleep(ctx, 250*time.Millisecond)
		if times, err = probe.cpuTimes(ctx); err != nil {
			return hostsvc.MachineStats{}, fmt.Errorf("read CPU times: %w", err)
		}
	}
	memory, err := probe.memory(ctx)
	if err != nil {
		return hostsvc.MachineStats{}, fmt.Errorf("read memory: %w", err)
	}
	stats := hostsvc.MachineStats{
		Timestamp:       now().UnixMilli(),
		CPUPercent:      cpuPercent(s.previous, times),
		MemoryUsed:      memory.Used,
		MemoryTotal:     memory.Total,
		MemoryAvailable: memory.Available,
	}
	s.previous = times
	if name, err := probe.hostname(); err == nil {
		stats.Hostname = shortHostname(name)
	}
	// The rest is detail for the hover card; a failure leaves it blank.
	if info, err := probe.info(ctx); err == nil {
		stats.OS = osLabel(info)
		stats.UptimeSeconds = info.Uptime
		if stats.Hostname == "" {
			stats.Hostname = shortHostname(info.Hostname)
		}
	}
	if cores, err := probe.cores(ctx); err == nil {
		stats.Cores = cores
	}
	if swap, err := probe.swap(ctx); err == nil {
		stats.SwapUsed, stats.SwapTotal = swap.Used, swap.Total
	}
	if avg, err := probe.load(ctx); err == nil {
		stats.Load = []float64{avg.Load1, avg.Load5, avg.Load15}
	}
	s.at, s.stats = now(), stats
	return stats, nil
}

func cpuPercent(before, after cpu.TimesStat) float64 {
	total := cpuSeconds(after) - cpuSeconds(before)
	busy := total - (after.Idle - before.Idle) - (after.Iowait - before.Iowait)
	if total <= 0 || busy <= 0 {
		return 0
	}
	return min(100, busy/total*100)
}

// cpuSeconds sums every CPU state. Guest time is already part of user time
// on Linux, so it is not added again.
func cpuSeconds(t cpu.TimesStat) float64 {
	return t.User + t.System + t.Idle + t.Nice + t.Iowait + t.Irq + t.Softirq + t.Steal
}

// shortHostname drops a DNS domain and macOS's ".local" suffix.
func shortHostname(name string) string {
	name, _, _ = strings.Cut(strings.TrimSpace(name), ".")
	return name
}

func osLabel(info *host.InfoStat) string {
	switch {
	case info.Platform == "darwin":
		return strings.TrimSpace("macOS " + info.PlatformVersion)
	case info.Platform != "":
		return strings.TrimSpace(info.Platform + " " + info.PlatformVersion)
	default:
		return info.OS
	}
}
