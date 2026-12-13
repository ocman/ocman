package local

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
)

func fakeMachineProbe(samples []cpu.TimesStat) (*machineProbe, *int, *int) {
	reads, sleeps := 0, 0
	return &machineProbe{
		hostname: func() (string, error) { return "dries-mbp.local", nil },
		info: func(context.Context) (*host.InfoStat, error) {
			return &host.InfoStat{Hostname: "ignored", Platform: "darwin", PlatformVersion: "26.1", Uptime: 3600}, nil
		},
		cpuTimes: func(context.Context) (cpu.TimesStat, error) {
			sample := samples[min(reads, len(samples)-1)]
			reads++
			return sample, nil
		},
		cores: func(context.Context) (int, error) { return 8, nil },
		memory: func(context.Context) (*mem.VirtualMemoryStat, error) {
			return &mem.VirtualMemoryStat{Total: 32, Used: 12, Available: 20}, nil
		},
		swap:  func(context.Context) (*mem.SwapMemoryStat, error) { return &mem.SwapMemoryStat{Total: 8, Used: 1}, nil },
		load:  func(context.Context) (*load.AvgStat, error) { return &load.AvgStat{Load1: 1, Load5: 2, Load15: 3}, nil },
		sleep: func(context.Context, time.Duration) { sleeps++ },
	}, &reads, &sleeps
}

func TestMachineSamplerReadsDeltasAndCaches(t *testing.T) {
	probe, reads, sleeps := fakeMachineProbe([]cpu.TimesStat{
		{User: 10, Idle: 90},
		{User: 30, Idle: 170}, // +20 busy of +100 total = 20%
		{User: 80, Idle: 220}, // +50 busy of +100 total = 50%
	})
	s := &machineSampler{probe: probe}
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	first, err := s.read(t.Context(), clock)
	if err != nil {
		t.Fatal(err)
	}
	if first.CPUPercent != 20 || *sleeps != 1 || *reads != 2 {
		t.Fatalf("first sample=%+v sleeps=%d reads=%d", first, *sleeps, *reads)
	}
	if first.Hostname != "dries-mbp" || first.OS != "macOS 26.1" || first.UptimeSeconds != 3600 || first.Cores != 8 ||
		first.MemoryUsed != 12 || first.MemoryTotal != 32 || first.MemoryAvailable != 20 || first.SwapUsed != 1 || first.SwapTotal != 8 ||
		len(first.Load) != 3 || first.Load[2] != 3 || first.Timestamp != now.UnixMilli() {
		t.Fatalf("details missing: %+v", first)
	}
	now = now.Add(time.Second)
	if cached, _ := s.read(t.Context(), clock); cached.CPUPercent != 20 || *reads != 2 {
		t.Fatalf("cache bypassed: %+v reads=%d", cached, *reads)
	}
	now = now.Add(machineStatsCacheTTL)
	second, _ := s.read(t.Context(), clock)
	if second.CPUPercent != 50 || *sleeps != 1 {
		t.Fatalf("second=%+v sleeps=%d", second, *sleeps)
	}
}

func TestMachineSamplerOptionalDetailsAndFailures(t *testing.T) {
	probe, _, _ := fakeMachineProbe([]cpu.TimesStat{{User: 1}})
	fail := errors.New("boom")
	probe.hostname = func() (string, error) { return "", fail }
	probe.info = func(context.Context) (*host.InfoStat, error) {
		return &host.InfoStat{Hostname: "fractal.lan", Platform: "arch"}, nil
	}
	probe.cores = func(context.Context) (int, error) { return 0, fail }
	probe.swap = func(context.Context) (*mem.SwapMemoryStat, error) { return nil, fail }
	probe.load = func(context.Context) (*load.AvgStat, error) { return nil, fail }
	stats, err := (&machineSampler{probe: probe}).read(t.Context(), time.Now)
	if err != nil || stats.Hostname != "fractal" || stats.OS != "arch" || stats.Cores != 0 || stats.SwapTotal != 0 || stats.Load != nil || stats.CPUPercent != 0 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}

	probe.memory = func(context.Context) (*mem.VirtualMemoryStat, error) { return nil, fail }
	if _, err := (&machineSampler{probe: probe}).read(t.Context(), time.Now); !errors.Is(err, fail) {
		t.Fatalf("memory failure hidden: %v", err)
	}
	probe.cpuTimes = func(context.Context) (cpu.TimesStat, error) { return cpu.TimesStat{}, fail }
	if _, err := (&machineSampler{probe: probe}).read(t.Context(), time.Now); !errors.Is(err, fail) {
		t.Fatalf("CPU failure hidden: %v", err)
	}
	calls := 0
	probe.cpuTimes = func(context.Context) (cpu.TimesStat, error) {
		calls++
		if calls > 1 {
			return cpu.TimesStat{}, fail
		}
		return cpu.TimesStat{}, nil
	}
	if _, err := (&machineSampler{probe: probe}).read(t.Context(), time.Now); !errors.Is(err, fail) {
		t.Fatalf("second CPU failure hidden: %v", err)
	}
}

func TestCPUPercentAndLabels(t *testing.T) {
	if got := cpuPercent(cpu.TimesStat{User: 10, Idle: 10}, cpu.TimesStat{User: 5, Idle: 10}); got != 0 {
		t.Fatalf("counter reset gave %v", got)
	}
	if got := cpuPercent(cpu.TimesStat{Idle: 10, Iowait: 0}, cpu.TimesStat{System: 10, Idle: 20, Iowait: 10}); got < 33.3 || got > 33.4 {
		t.Fatalf("iowait counted busy: %v", got)
	}
	for _, tc := range []struct {
		info host.InfoStat
		want string
	}{
		{host.InfoStat{Platform: "darwin", PlatformVersion: "26"}, "macOS 26"},
		{host.InfoStat{Platform: "ubuntu", PlatformVersion: "24.04"}, "ubuntu 24.04"},
		{host.InfoStat{OS: "freebsd"}, "freebsd"},
	} {
		if got := osLabel(&tc.info); got != tc.want {
			t.Errorf("osLabel(%+v)=%q want %q", tc.info, got, tc.want)
		}
	}
}

func TestDefaultMachineProbeReadsThisMachine(t *testing.T) {
	stats, err := (&machineSampler{}).read(t.Context(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if stats.MemoryTotal == 0 || stats.Hostname == "" || stats.CPUPercent < 0 || stats.CPUPercent > 100 {
		t.Fatalf("implausible sample: %+v", stats)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	defaultMachineProbe.sleep(ctx, time.Hour) // returns at once when cancelled
}

func TestHostMachineStatsIncludesManagedUsage(t *testing.T) {
	probe, _, _ := fakeMachineProbe([]cpu.TimesStat{{User: 1}})
	h := &Host{machine: machineSampler{probe: probe}}
	stats, err := h.MachineStats(t.Context())
	if err != nil || stats.Managed == nil || stats.Managed.Processes == 0 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	probe.memory = func(context.Context) (*mem.VirtualMemoryStat, error) { return nil, errors.New("boom") }
	if _, err := (&Host{machine: machineSampler{probe: probe}}).MachineStats(t.Context()); err == nil {
		t.Fatal("memory failure hidden")
	}
}

func TestMachineSamplerResamplesAStaleBaseline(t *testing.T) {
	probe, reads, sleeps := fakeMachineProbe([]cpu.TimesStat{
		{User: 10, Idle: 90},
		{User: 30, Idle: 170},
		{User: 1030, Idle: 170}, // long gap: mostly busy on average
		{User: 1040, Idle: 260}, // fresh pair: +10 busy of +100 = 10%
	})
	s := &machineSampler{probe: probe}
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	if _, err := s.read(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	now = now.Add(machineBaselineMaxAge + time.Second)
	stats, err := s.read(t.Context(), clock)
	if err != nil || stats.CPUPercent != 10 || *sleeps != 2 || *reads != 4 {
		t.Fatalf("stats=%+v err=%v sleeps=%d reads=%d", stats, err, *sleeps, *reads)
	}
}

func TestManagedUsageIsCachedAndNormalised(t *testing.T) {
	var s machineSampler
	calls := 0
	read := func(context.Context) (hostsvc.ResourceSnapshot, error) {
		calls++
		return hostsvc.ResourceSnapshot{
			ResourcePoint: hostsvc.ResourcePoint{CPUPercent: 200, MemoryBytes: 2048},
			Processes:     []hostsvc.ResourceProcess{{PID: 1}, {PID: 2}},
		}, nil
	}
	start := time.Unix(1000, 0)
	got := s.managedUsage(t.Context(), start, 8, read)
	if got == nil || got.CPUPercent != 25 || got.MemoryBytes != 2048 || got.Processes != 2 {
		t.Fatalf("managed = %+v", got)
	}
	if s.managedUsage(t.Context(), start.Add(managedUsageTTL-time.Second), 8, read) != got || calls != 1 {
		t.Fatalf("process walk repeated within the TTL: calls=%d", calls)
	}
	if again := s.managedUsage(t.Context(), start.Add(managedUsageTTL), 0, read); again == got || again.CPUPercent != 100 || calls != 2 {
		t.Fatalf("expired summary not refreshed or unknown cores not clamped: %+v calls=%d", again, calls)
	}
	failing := func(context.Context) (hostsvc.ResourceSnapshot, error) {
		return hostsvc.ResourceSnapshot{}, errors.New("ps failed")
	}
	if s.managedUsage(t.Context(), start.Add(2*managedUsageTTL), 8, failing) != nil {
		t.Fatal("stale summary survived a failed walk")
	}
}

func TestManagedUsageIgnoresCancelledWalks(t *testing.T) {
	var s machineSampler
	start := time.Unix(1000, 0)
	good := s.managedUsage(t.Context(), start, 1, func(context.Context) (hostsvc.ResourceSnapshot, error) {
		return hostsvc.ResourceSnapshot{ResourcePoint: hostsvc.ResourcePoint{CPUPercent: 10}}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := func(context.Context) (hostsvc.ResourceSnapshot, error) {
		cancel()
		return hostsvc.ResourceSnapshot{}, context.Canceled
	}
	if got := s.managedUsage(ctx, start.Add(managedUsageTTL), 1, cancelled); got != good {
		t.Fatalf("cancelled walk replaced the shared summary: %+v", got)
	}
	calls := 0
	live := func(context.Context) (hostsvc.ResourceSnapshot, error) {
		calls++
		return hostsvc.ResourceSnapshot{ResourcePoint: hostsvc.ResourcePoint{CPUPercent: 20}}, nil
	}
	if got := s.managedUsage(t.Context(), start.Add(managedUsageTTL+time.Second), 1, live); calls != 1 || got.CPUPercent != 20 {
		t.Fatalf("next live poll did not retry: calls=%d got=%+v", calls, got)
	}
}
