package hostsvc

import "context"

// MachineStatsViewer is optional for hosts that can report machine-wide usage.
type MachineStatsViewer interface {
	MachineStats(context.Context) (MachineStats, error)
}

// MachineStats is one whole-machine usage sample. Managed* fields describe
// the processes ocman owns on that machine and are zero when unknown.
type MachineStats struct {
	Timestamp       int64         `json:"timestamp"`
	Hostname        string        `json:"hostname"`
	OS              string        `json:"os,omitempty"`
	UptimeSeconds   uint64        `json:"uptimeSeconds,omitempty"`
	CPUPercent      float64       `json:"cpuPercent"`
	Cores           int           `json:"cores,omitempty"`
	Load            []float64     `json:"load,omitempty"`
	MemoryUsed      uint64        `json:"memoryUsed"`
	MemoryTotal     uint64        `json:"memoryTotal"`
	MemoryAvailable uint64        `json:"memoryAvailable,omitempty"`
	SwapUsed        uint64        `json:"swapUsed,omitempty"`
	SwapTotal       uint64        `json:"swapTotal,omitempty"`
	Managed         *ManagedUsage `json:"managed,omitempty"`
}

// ManagedUsage summarises ocman's own process tree on a machine. CPUPercent
// is a share of the whole machine (0-100), comparable to MachineStats.CPUPercent.
type ManagedUsage struct {
	CPUPercent  float64 `json:"cpuPercent"`
	MemoryBytes uint64  `json:"memoryBytes"`
	Processes   int     `json:"processes"`
}
