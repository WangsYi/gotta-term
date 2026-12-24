package sysmon

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestParsePosixOutputTwoSamplesAndGB10GPU(t *testing.T) {
	sample1 := `===META===
dgx-1
Linux 7.0.0-1019-nvidia aarch64
20
86400.50 100.0
1.25 0.90 0.70 2/400 1234
model name	: ARM Neoverse
===STAT===
cpu  1000 0 200 8000 100 0 0 0
cpu0 500  0 100 4000 50  0 0 0
cpu1 500  0 100 4000 50  0 0 0
===TEMP===
47500
===MEM===
MemTotal:       127533356 kB
MemAvailable:    31365660 kB
Buffers:           500000 kB
Cached:           6000000 kB
SwapTotal:       16777216 kB
SwapFree:        14443424 kB
===NET===
    lo: 999999 0 0 0 0 0 0 0 999999 0 0 0 0 0 0 0
enp1s0: 100000 0 0 0 0 0 0 0 50000 0 0 0 0 0 0 0
===DISK===
Filesystem     1024-blocks     Used Available Capacity Mounted on
tmpfs              1024000     1000   1023000       1% /run
/dev/nvme0n1p2   500000000 200000000 300000000     40% /
/dev/nvme0n1p3   900000000 450000000 450000000     50% /home
===GPU===
0, NVIDIA GB10, 42, [N/A], [N/A], 47, 11.03, [N/A]
===PROC===
2335488 wangs 12.5 0.4 409600 Sl gotta-daemon
1234 root 3.1 0.1 102400 Ss sshd
`
	sample2 := `===META===
dgx-1
Linux 7.0.0-1019-nvidia aarch64
20
86402.50 100.0
1.30 0.92 0.71 2/400 1235
model name	: ARM Neoverse
===STAT===
cpu  1300 0 300 8500 200 0 0 0
cpu0 700  0 150 4200 100 0 0 0
cpu1 600  0 150 4300 100 0 0 0
===TEMP===
48000
===MEM===
MemTotal:       127533356 kB
MemAvailable:    31365660 kB
Buffers:           500000 kB
Cached:           6000000 kB
SwapTotal:       16777216 kB
SwapFree:        14443424 kB
===NET===
    lo: 1999999 0 0 0 0 0 0 0 1999999 0 0 0 0 0 0 0
enp1s0: 102048 0 0 0 0 0 0 0 51024 0 0 0 0 0 0 0
===DISK===
Filesystem     1024-blocks     Used Available Capacity Mounted on
tmpfs              1024000     1000   1023000       1% /run
/dev/nvme0n1p2   500000000 200000000 300000000     40% /
/dev/nvme0n1p3   900000000 450000000 450000000     50% /home
===GPU===
0, NVIDIA GB10, 42, [N/A], [N/A], 47, 11.03, [N/A]
===PROC===
2335488 wangs 12.5 0.4 409600 Sl gotta-daemon
1234 root 3.1 0.1 102400 Ss sshd
`
	ds := NewDeltaState()
	t0 := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	s1 := ParsePosixOutput(sample1, t0, ds)
	if s1.Host != "dgx-1" || s1.CPU.Cores != 20 || s1.UptimeSec != 86400 {
		t.Fatalf("unexpected sample1 meta: %+v", s1)
	}
	if !s1.CPU.HasTemp || math.Abs(s1.CPU.TempC-47.5) > 0.1 {
		t.Fatalf("unexpected temp: has=%v val=%v", s1.CPU.HasTemp, s1.CPU.TempC)
	}
	if len(s1.GPUs) != 1 || !s1.GPUs[0].HasUtil || s1.GPUs[0].HasMem || !s1.GPUs[0].HasPower {
		t.Fatalf("unexpected GB10 GPU parse: %+v", s1.GPUs)
	}
	if len(s1.Disks) != 2 || s1.Disks[0].Mount != "/" {
		t.Fatalf("expected virtual tmpfs filtered and / prioritized: %+v", s1.Disks)
	}
	if len(s1.Nets) != 1 || s1.Nets[0].Iface != "enp1s0" {
		t.Fatalf("expected loopback filtered: %+v", s1.Nets)
	}

	s2 := ParsePosixOutput(sample2, t0.Add(2*time.Second), ds)
	// Total delta: (300+100+500+100) = 1000, busy = 400 -> 40%.
	if math.Abs(s2.CPU.TotalPct-40.0) > 0.1 {
		t.Fatalf("CPU TotalPct = %.2f, want 40.0", s2.CPU.TotalPct)
	}
	if len(s2.CPU.PerCore) != 2 || math.Abs(s2.CPU.PerCore[0]-50.0) > 0.1 || math.Abs(s2.CPU.PerCore[1]-30.0) > 0.1 {
		t.Fatalf("unexpected per-core CPU: %+v", s2.CPU.PerCore)
	}
	if math.Abs(s2.TotalNetRx-1024.0) > 0.1 || math.Abs(s2.TotalNetTx-512.0) > 0.1 {
		t.Fatalf("unexpected net rates rx=%.2f tx=%.2f", s2.TotalNetRx, s2.TotalNetTx)
	}
	if len(s2.Procs) != 2 || s2.Procs[0].Name != "gotta-daemon" {
		t.Fatalf("unexpected procs: %+v", s2.Procs)
	}
	hist := NewHistory(4)
	hist.Push(s1)
	hist.Push(s2)
	if len(hist.CPU) != 2 || len(hist.GPU) != 2 {
		t.Fatalf("unexpected history lengths: %+v", hist)
	}
}

func TestCollectLocal(t *testing.T) {
	ds := NewDeltaState()
	s1 := CollectLocal(context.Background(), ds)
	if s1.Err != "" {
		t.Fatalf("CollectLocal sample1 error: %s", s1.Err)
	}
	if s1.CPU.Cores <= 0 || s1.Mem.TotalBytes == 0 {
		t.Fatalf("CollectLocal returned empty host metrics: %+v", s1)
	}
	time.Sleep(150 * time.Millisecond)
	s2 := CollectLocal(context.Background(), ds)
	if s2.Err != "" {
		t.Fatalf("CollectLocal sample2 error: %s", s2.Err)
	}
	if math.IsNaN(s2.CPU.TotalPct) || s2.CPU.TotalPct < 0 || s2.CPU.TotalPct > 100 {
		t.Fatalf("invalid CPU pct: %v", s2.CPU.TotalPct)
	}
	if len(s2.Disks) == 0 || len(s2.Procs) == 0 {
		t.Fatalf("expected non-empty disks=%d procs=%d", len(s2.Disks), len(s2.Procs))
	}
}
