// Package sysmon collects lightweight btop-style system performance snapshots
// for local Windows/POSIX hosts, WSL distros, and remote SSH hosts without CGO.
package sysmon

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Snapshot captures one point-in-time view of host performance metrics.
type Snapshot struct {
	TargetID    string
	Host        string
	OS          string
	Arch        string
	Kernel      string
	UptimeSec   uint64
	Load1       float64
	Load5       float64
	Load15      float64
	CPU         CPUStats
	Mem         MemStats
	GPUs        []GPUStats
	Nets        []NetStats
	Disks       []DiskStats
	Procs       []ProcStats
	TotalNetRx  float64 // aggregate bytes/sec across non-loopback interfaces
	TotalNetTx  float64 // aggregate bytes/sec across non-loopback interfaces
	CollectedAt time.Time
	Err         string
}

// CPUStats describes overall and per-core CPU utilization.
type CPUStats struct {
	Model     string
	Cores     int
	TotalPct  float64
	UserPct   float64
	SysPct    float64
	IOWaitPct float64
	PerCore   []float64
	TempC     float64
	HasTemp   bool
}

// MemStats describes RAM and swap/pagefile usage in bytes.
type MemStats struct {
	TotalBytes     uint64
	UsedBytes      uint64
	AvailBytes     uint64
	CachedBytes    uint64
	UsedPct        float64
	SwapTotalBytes uint64
	SwapUsedBytes  uint64
	SwapPct        float64
}

// GPUStats describes one GPU device reported by nvidia-smi (when available).
// Unified-memory GPUs (e.g. NVIDIA GB10) leave HasMem false while reporting
// utilization, temperature, and power cleanly.
type GPUStats struct {
	Index       int
	Name        string
	UtilPct     float64
	HasUtil     bool
	MemUsedMB   float64
	MemTotalMB  float64
	HasMem      bool
	TempC       float64
	HasTemp     bool
	PowerW      float64
	PowerLimitW float64
	HasPower    bool
}

// DiskStats describes one mounted filesystem/fixed drive.
type DiskStats struct {
	Mount      string
	FS         string
	TotalBytes uint64
	UsedBytes  uint64
	FreeBytes  uint64
	UsedPct    float64
}

// NetStats describes throughput and totals for one network interface.
type NetStats struct {
	Iface         string
	RxBytesPerSec float64
	TxBytesPerSec float64
	RxTotalBytes  uint64
	TxTotalBytes  uint64
}

// ProcStats describes one running process entry.
type ProcStats struct {
	PID      int
	User     string
	Name     string
	Command  string
	CPUPct   float64
	MemPct   float64
	RSSBytes uint64
	State    string
}

type cpuTick struct {
	total  uint64
	user   uint64
	sys    uint64
	idle   uint64
	iowait uint64
}

type netTick struct {
	rx uint64
	tx uint64
}

type procTick struct {
	cpuTime uint64 // 100ns units on Windows
}

// DeltaState stores the previous sample's cumulative counters for computing
// accurate CPU percentages, network rates, and Windows per-process CPU%.
type DeltaState struct {
	prevTime  time.Time
	hasCPU    bool
	cpuTotal  cpuTick
	cpuCores  []cpuTick
	hasNet    bool
	nets      map[string]netTick
	hasProcs  bool
	procs     map[int]procTick
	cpuModel  string
	numCores  int
}

// NewDeltaState allocates an empty DeltaState.
func NewDeltaState() *DeltaState {
	return &DeltaState{
		nets:  map[string]netTick{},
		procs: map[int]procTick{},
	}
}

const defaultHistoryLen = 48

// History keeps bounded ring-buffer sparkline series for btop-style graphs.
type History struct {
	MaxLen int
	CPU    []float64
	Mem    []float64
	GPU    []float64
	NetRx  []float64
	NetTx  []float64
}

// NewHistory returns a History retaining up to maxLen samples.
func NewHistory(maxLen int) *History {
	if maxLen <= 0 {
		maxLen = defaultHistoryLen
	}
	return &History{MaxLen: maxLen}
}

// Push appends the key utilization/rate values from s to each ring buffer.
func (h *History) Push(s Snapshot) {
	if h == nil {
		return
	}
	maxLen := h.MaxLen
	if maxLen <= 0 {
		maxLen = defaultHistoryLen
	}
	h.CPU = appendBounded(h.CPU, clampPct(s.CPU.TotalPct), maxLen)
	h.Mem = appendBounded(h.Mem, clampPct(s.Mem.UsedPct), maxLen)
	var gpuMax float64
	for _, g := range s.GPUs {
		if g.HasUtil && g.UtilPct > gpuMax {
			gpuMax = g.UtilPct
		}
	}
	h.GPU = appendBounded(h.GPU, clampPct(gpuMax), maxLen)
	h.NetRx = appendBounded(h.NetRx, max(0, s.TotalNetRx), maxLen)
	h.NetTx = appendBounded(h.NetTx, max(0, s.TotalNetTx), maxLen)
}

func appendBounded(dst []float64, v float64, maxLen int) []float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	dst = append(dst, v)
	if len(dst) > maxLen {
		dst = append(dst[:0], dst[len(dst)-maxLen:]...)
	}
	return dst
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// FormatBytes formats a byte count into a compact human-readable string (e.g. "91.7G").
func FormatBytes(b uint64) string {
	const (
		KB = 1024.0
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)
	f := float64(b)
	switch {
	case f >= TB:
		return fmt.Sprintf("%.1fT", f/TB)
	case f >= GB:
		return fmt.Sprintf("%.1fG", f/GB)
	case f >= MB:
		return fmt.Sprintf("%.1fM", f/MB)
	case f >= KB:
		return fmt.Sprintf("%.0fK", f/KB)
	default:
		return fmt.Sprintf("%dB", b)
	}
}

// FormatRate formats bytes/second into a compact rate string (e.g. "12.4M/s").
func FormatRate(bps float64) string {
	if math.IsNaN(bps) || math.IsInf(bps, 0) || bps <= 0 {
		return "0B/s"
	}
	const (
		KB = 1024.0
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bps >= GB:
		return fmt.Sprintf("%.1fG/s", bps/GB)
	case bps >= MB:
		return fmt.Sprintf("%.1fM/s", bps/MB)
	case bps >= KB:
		return fmt.Sprintf("%.0fK/s", bps/KB)
	default:
		return fmt.Sprintf("%.0fB/s", bps)
	}
}

// FormatUptime formats seconds into a compact duration (e.g. "3d 14h 22m").
func FormatUptime(sec uint64) string {
	if sec == 0 {
		return "—"
	}
	days := sec / 86400
	rem := sec % 86400
	hours := rem / 3600
	mins := (rem % 3600) / 60
	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%dd", days))
	}
	if hours > 0 || days > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	parts = append(parts, fmt.Sprintf("%dm", mins))
	return strings.Join(parts, " ")
}
