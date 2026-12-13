package hostsvc

import "context"

// MachineStatsViewer is optional for hosts that can report machine-wide usage.
type MachineStatsViewer interface {
	MachineStats(context.Context) (MachineStats, error)
}

// MachineStats is one whole-machine usage sample. Detail fields are zero when
// the owner cannot read them.
type MachineStats struct {
	Timestamp       int64     `json:"timestamp"`
	Hostname        string    `json:"hostname"`
	OS              string    `json:"os,omitempty"`
	UptimeSeconds   uint64    `json:"uptimeSeconds,omitempty"`
	CPUPercent      float64   `json:"cpuPercent"`
	Cores           int       `json:"cores,omitempty"`
	Load            []float64 `json:"load,omitempty"`
	MemoryUsed      uint64    `json:"memoryUsed"`
	MemoryTotal     uint64    `json:"memoryTotal"`
	MemoryAvailable uint64    `json:"memoryAvailable,omitempty"`
	SwapUsed        uint64    `json:"swapUsed,omitempty"`
	SwapTotal       uint64    `json:"swapTotal,omitempty"`
}
