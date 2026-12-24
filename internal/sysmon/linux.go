package sysmon

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SSHExecer runs a one-shot shell script over an existing SSH transport.
type SSHExecer interface {
	Exec(script string, timeout time.Duration) ([]byte, error)
}

// PosixCollectScript returns a single POSIX sh script that emits tagged
// sections for Linux/WSL/SSH hosts in one roundtrip.
func PosixCollectScript() string {
	return `
echo "===META==="
hostname 2>/dev/null || echo ""
uname -s -r -m 2>/dev/null || echo ""
nproc 2>/dev/null || echo "1"
head -n 1 /proc/uptime 2>/dev/null || echo ""
head -n 1 /proc/loadavg 2>/dev/null || echo ""
grep -m 1 -E '^(model name|Hardware|Processor)[[:space:]]*:' /proc/cpuinfo 2>/dev/null || true
echo "===STAT==="
grep -E '^cpu' /proc/stat 2>/dev/null || true
echo "===TEMP==="
for z in /sys/class/thermal/thermal_zone*/temp; do [ -r "$z" ] && cat "$z" 2>/dev/null && break; done || true
echo "===MEM==="
cat /proc/meminfo 2>/dev/null || true
echo "===NET==="
tail -n +3 /proc/net/dev 2>/dev/null || true
echo "===DISK==="
df -P -B1 2>/dev/null || df -Pk 2>/dev/null || true
echo "===GPU==="
if command -v nvidia-smi >/dev/null 2>&1; then
  nvidia-smi --query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,power.limit --format=csv,noheader,nounits 2>/dev/null || true
fi
echo "===PROC==="
ps -eo pid=,user=,pcpu=,pmem=,rss=,stat=,comm= --sort=-pcpu 2>/dev/null | head -n 30 || ps -eo pid=,user=,pcpu=,pmem=,rss=,stat=,comm= 2>/dev/null | head -n 30 || true
`
}

// CollectSSH collects a performance snapshot from a remote POSIX SSH host.
func CollectSSH(ctx context.Context, execer SSHExecer, host string, prev *DeltaState) Snapshot {
	now := time.Now()
	if execer == nil {
		return Snapshot{TargetID: "ssh:" + host, Host: host, CollectedAt: now, Err: "ssh client unavailable"}
	}
	timeout := 8 * time.Second
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			if d := time.Until(dl); d > 0 && d < timeout {
				timeout = d
			}
		}
	}
	out, err := execer.Exec(PosixCollectScript(), timeout)
	if err != nil && len(out) == 0 {
		return Snapshot{TargetID: "ssh:" + host, Host: host, CollectedAt: now, Err: err.Error()}
	}
	snap := ParsePosixOutput(string(out), now, prev)
	snap.TargetID = "ssh:" + host
	if snap.Host == "" {
		snap.Host = host
	}
	return snap
}

// CollectWSL collects a performance snapshot inside a Windows WSL distro.
func CollectWSL(ctx context.Context, distro string, prev *DeltaState) Snapshot {
	distro = strings.TrimSpace(distro)
	now := time.Now()
	targetID := "wsl:" + distro
	if runtime.GOOS != "windows" || distro == "" {
		return Snapshot{TargetID: targetID, Host: distro, CollectedAt: now, Err: "wsl unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "wsl.exe", "-d", distro, "--", "sh", "-s")
	cmd.Stdin = strings.NewReader(PosixCollectScript() + "\n")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return Snapshot{TargetID: targetID, Host: distro, CollectedAt: now, Err: err.Error()}
	}
	snap := ParsePosixOutput(string(out), now, prev)
	snap.TargetID = targetID
	if snap.Host == "" {
		snap.Host = distro
	}
	return snap
}

// ParsePosixOutput parses the output of PosixCollectScript into a Snapshot,
// updating prev with the latest tick/byte counters for delta calculations.
func ParsePosixOutput(raw string, now time.Time, prev *DeltaState) Snapshot {
	if prev == nil {
		prev = NewDeltaState()
	}
	snap := Snapshot{CollectedAt: now}
	dt := now.Sub(prev.prevTime).Seconds()
	if prev.prevTime.IsZero() || dt <= 0 {
		dt = 0
	}

	section := ""
	var (
		metaLines   []string
		statTotal   cpuTick
		hasStatTot  bool
		statCores   []cpuTick
		memInfo     = map[string]uint64{}
		newNets     = map[string]netTick{}
		disks       []DiskStats
		dfIsKB      bool
		dfChecked   bool
		gpus        []GPUStats
		procs       []ProcStats
	)

	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "===") && strings.HasSuffix(tr, "===") {
			section = strings.Trim(tr, "=")
			continue
		}
		if tr == "" {
			continue
		}
		switch section {
		case "META":
			metaLines = append(metaLines, tr)
		case "STAT":
			fields := strings.Fields(tr)
			if len(fields) < 5 {
				continue
			}
			tk := parseProcStatFields(fields[1:])
			if fields[0] == "cpu" {
				statTotal = tk
				hasStatTot = true
			} else if strings.HasPrefix(fields[0], "cpu") {
				statCores = append(statCores, tk)
			}
		case "TEMP":
			if !snap.CPU.HasTemp {
				if v, err := strconv.ParseFloat(tr, 64); err == nil && v > 0 {
					if v > 200 {
						v /= 1000.0
					}
					snap.CPU.TempC = v
					snap.CPU.HasTemp = true
				}
			}
		case "MEM":
			k, rest, ok := strings.Cut(tr, ":")
			if !ok {
				continue
			}
			fs := strings.Fields(rest)
			if len(fs) == 0 {
				continue
			}
			if val, err := strconv.ParseUint(fs[0], 10, 64); err == nil {
				// /proc/meminfo reports values in KiB.
				memInfo[strings.TrimSpace(k)] = val * 1024
			}
		case "NET":
			iface, rest, ok := strings.Cut(tr, ":")
			if !ok {
				continue
			}
			iface = strings.TrimSpace(iface)
			if iface == "" || iface == "lo" || strings.HasPrefix(iface, "lo") {
				continue
			}
			fs := strings.Fields(rest)
			if len(fs) < 9 {
				continue
			}
			rx, _ := strconv.ParseUint(fs[0], 10, 64)
			tx, _ := strconv.ParseUint(fs[8], 10, 64)
			newNets[iface] = netTick{rx: rx, tx: tx}
		case "DISK":
			if !dfChecked {
				dfChecked = true
				low := strings.ToLower(tr)
				if strings.Contains(low, "1024-blocks") || strings.Contains(low, "1k-blocks") {
					dfIsKB = true
				}
				if strings.HasPrefix(low, "filesystem") {
					continue
				}
			}
			fs := strings.Fields(tr)
			if len(fs) < 6 {
				continue
			}
			src := fs[0]
			mount := fs[len(fs)-1]
			if isVirtualFS(src, mount) {
				continue
			}
			total, e1 := strconv.ParseUint(fs[1], 10, 64)
			used, e2 := strconv.ParseUint(fs[2], 10, 64)
			avail, e3 := strconv.ParseUint(fs[3], 10, 64)
			if e1 != nil || e2 != nil || e3 != nil || total == 0 {
				continue
			}
			if dfIsKB {
				total *= 1024
				used *= 1024
				avail *= 1024
			}
			disks = append(disks, DiskStats{
				FS:         src,
				Mount:      mount,
				TotalBytes: total,
				UsedBytes:  used,
				FreeBytes:  avail,
				UsedPct:    clampPct(float64(used) / float64(total) * 100),
			})
		case "GPU":
			if g, ok := parseNvidiaSMILine(tr); ok {
				gpus = append(gpus, g)
			}
		case "PROC":
			fs := strings.Fields(tr)
			if len(fs) < 7 {
				continue
			}
			pid, err := strconv.Atoi(fs[0])
			if err != nil {
				continue
			}
			pcpu, _ := strconv.ParseFloat(fs[2], 64)
			pmem, _ := strconv.ParseFloat(fs[3], 64)
			rssKB, _ := strconv.ParseUint(fs[4], 10, 64)
			state := fs[5]
			name := strings.Join(fs[6:], " ")
			procs = append(procs, ProcStats{
				PID:      pid,
				User:     fs[1],
				Name:     name,
				Command:  name,
				CPUPct:   pcpu,
				MemPct:   pmem,
				RSSBytes: rssKB * 1024,
				State:    state,
			})
		}
	}

	// META parsing.
	if len(metaLines) >= 1 {
		snap.Host = metaLines[0]
	}
	if len(metaLines) >= 2 {
		parts := strings.Fields(metaLines[1])
		if len(parts) >= 1 {
			snap.OS = parts[0]
		}
		if len(parts) >= 2 {
			snap.Kernel = parts[1]
		}
		if len(parts) >= 3 {
			snap.Arch = parts[2]
		}
	}
	if len(metaLines) >= 3 {
		if n, err := strconv.Atoi(metaLines[2]); err == nil && n > 0 {
			snap.CPU.Cores = n
		}
	}
	if len(metaLines) >= 4 {
		fs := strings.Fields(metaLines[3])
		if len(fs) >= 1 {
			if up, err := strconv.ParseFloat(fs[0], 64); err == nil && up >= 0 {
				snap.UptimeSec = uint64(up)
			}
		}
	}
	if len(metaLines) >= 5 {
		fs := strings.Fields(metaLines[4])
		if len(fs) >= 3 {
			snap.Load1, _ = strconv.ParseFloat(fs[0], 64)
			snap.Load5, _ = strconv.ParseFloat(fs[1], 64)
			snap.Load15, _ = strconv.ParseFloat(fs[2], 64)
		}
	}
	if len(metaLines) >= 6 {
		if _, val, ok := strings.Cut(metaLines[5], ":"); ok {
			snap.CPU.Model = strings.TrimSpace(val)
		}
	}

	// CPU delta calculations.
	if len(statCores) > 0 && snap.CPU.Cores == 0 {
		snap.CPU.Cores = len(statCores)
	}
	if hasStatTot {
		if prev.hasCPU {
			snap.CPU.TotalPct, snap.CPU.UserPct, snap.CPU.SysPct, snap.CPU.IOWaitPct = diffCPUTick(prev.cpuTotal, statTotal)
		}
		if prev.hasCPU && len(prev.cpuCores) == len(statCores) {
			snap.CPU.PerCore = make([]float64, len(statCores))
			for i := range statCores {
				pct, _, _, _ := diffCPUTick(prev.cpuCores[i], statCores[i])
				snap.CPU.PerCore[i] = pct
			}
		} else if len(statCores) > 0 {
			snap.CPU.PerCore = make([]float64, len(statCores))
		}
		prev.cpuTotal = statTotal
		prev.cpuCores = statCores
		prev.hasCPU = true
	}

	// Memory & Swap.
	if tot := memInfo["MemTotal"]; tot > 0 {
		avail, hasAvail := memInfo["MemAvailable"]
		if !hasAvail {
			avail = memInfo["MemFree"] + memInfo["Buffers"] + memInfo["Cached"] + memInfo["SReclaimable"]
		}
		cached := memInfo["Cached"] + memInfo["Buffers"] + memInfo["SReclaimable"]
		var used uint64
		if tot > avail {
			used = tot - avail
		}
		snap.Mem.TotalBytes = tot
		snap.Mem.AvailBytes = avail
		snap.Mem.CachedBytes = cached
		snap.Mem.UsedBytes = used
		snap.Mem.UsedPct = clampPct(float64(used) / float64(tot) * 100)
	}
	if swTot := memInfo["SwapTotal"]; swTot > 0 {
		swFree := memInfo["SwapFree"]
		var swUsed uint64
		if swTot > swFree {
			swUsed = swTot - swFree
		}
		snap.Mem.SwapTotalBytes = swTot
		snap.Mem.SwapUsedBytes = swUsed
		snap.Mem.SwapPct = clampPct(float64(swUsed) / float64(swTot) * 100)
	}

	// Network deltas.
	var nets []NetStats
	for iface, cur := range newNets {
		ns := NetStats{
			Iface:        iface,
			RxTotalBytes: cur.rx,
			TxTotalBytes: cur.tx,
		}
		if prev.hasNet && dt > 0 {
			if old, ok := prev.nets[iface]; ok {
				if cur.rx >= old.rx {
					ns.RxBytesPerSec = float64(cur.rx-old.rx) / dt
				}
				if cur.tx >= old.tx {
					ns.TxBytesPerSec = float64(cur.tx-old.tx) / dt
				}
			}
		}
		snap.TotalNetRx += ns.RxBytesPerSec
		snap.TotalNetTx += ns.TxBytesPerSec
		nets = append(nets, ns)
	}
	sort.Slice(nets, func(i, j int) bool {
		return (nets[i].RxBytesPerSec + nets[i].TxBytesPerSec) > (nets[j].RxBytesPerSec + nets[j].TxBytesPerSec)
	})
	snap.Nets = nets
	prev.nets = newNets
	prev.hasNet = true

	// Prioritize "/" and "/home", then largest mounts, cap at 6.
	sort.SliceStable(disks, func(i, j int) bool {
		pi, pj := diskPriority(disks[i].Mount), diskPriority(disks[j].Mount)
		if pi != pj {
			return pi < pj
		}
		return disks[i].TotalBytes > disks[j].TotalBytes
	})
	if len(disks) > 6 {
		disks = disks[:6]
	}
	snap.Disks = disks
	snap.GPUs = gpus
	snap.Procs = procs
	prev.prevTime = now
	return snap
}

func parseProcStatFields(fields []string) cpuTick {
	vals := make([]uint64, len(fields))
	for i, f := range fields {
		vals[i], _ = strconv.ParseUint(f, 10, 64)
	}
	var tk cpuTick
	for _, v := range vals {
		tk.total += v
	}
	if len(vals) > 0 {
		tk.user += vals[0]
	}
	if len(vals) > 1 {
		tk.user += vals[1] // nice
	}
	if len(vals) > 2 {
		tk.sys += vals[2]
	}
	if len(vals) > 3 {
		tk.idle += vals[3]
	}
	if len(vals) > 4 {
		tk.iowait += vals[4]
	}
	if len(vals) > 5 {
		tk.sys += vals[5] // irq
	}
	if len(vals) > 6 {
		tk.sys += vals[6] // softirq
	}
	return tk
}

func diffCPUTick(old, cur cpuTick) (totalPct, userPct, sysPct, ioPct float64) {
	if cur.total <= old.total {
		return 0, 0, 0, 0
	}
	dTot := float64(cur.total - old.total)
	dIdle := float64(0)
	if cur.idle > old.idle {
		dIdle = float64(cur.idle - old.idle)
	}
	dIO := float64(0)
	if cur.iowait > old.iowait {
		dIO = float64(cur.iowait - old.iowait)
	}
	dUser := float64(0)
	if cur.user > old.user {
		dUser = float64(cur.user - old.user)
	}
	dSys := float64(0)
	if cur.sys > old.sys {
		dSys = float64(cur.sys - old.sys)
	}
	busy := dTot - dIdle - dIO
	if busy < 0 {
		busy = 0
	}
	return clampPct(busy / dTot * 100),
		clampPct(dUser / dTot * 100),
		clampPct(dSys / dTot * 100),
		clampPct(dIO / dTot * 100)
}

func isVirtualFS(src, mount string) bool {
	s := strings.ToLower(src)
	m := strings.ToLower(mount)
	switch s {
	case "tmpfs", "devtmpfs", "squashfs", "overlay", "proc", "sysfs", "cgroup", "cgroup2",
		"efivarfs", "devpts", "nsfs", "fuse.lxcfs", "mqueue", "debugfs", "tracefs", "udev", "none":
		return true
	}
	for _, pfx := range []string{"/sys", "/proc", "/dev", "/run", "/snap", "/boot/efi"} {
		if m == pfx || strings.HasPrefix(m, pfx+"/") {
			return true
		}
	}
	return false
}

func diskPriority(mount string) int {
	switch mount {
	case "/":
		return 0
	case "/home":
		return 1
	default:
		return 2
	}
}

func parseOptFloat(s string) (float64, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, false
	}
	low := strings.ToLower(t)
	if low == "[n/a]" || low == "n/a" || low == "na" || low == "[not supported]" || low == "err!" {
		return 0, false
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseNvidiaSMILine(line string) (GPUStats, bool) {
	cols := strings.Split(line, ",")
	if len(cols) < 2 {
		return GPUStats{}, false
	}
	var g GPUStats
	g.Index, _ = strconv.Atoi(strings.TrimSpace(cols[0]))
	g.Name = strings.TrimSpace(cols[1])
	if g.Name == "" {
		return GPUStats{}, false
	}
	if len(cols) >= 3 {
		if v, ok := parseOptFloat(cols[2]); ok {
			g.UtilPct = clampPct(v)
			g.HasUtil = true
		}
	}
	if len(cols) >= 5 {
		used, okU := parseOptFloat(cols[3])
		tot, okT := parseOptFloat(cols[4])
		if okU && okT && tot > 0 {
			g.MemUsedMB = used
			g.MemTotalMB = tot
			g.HasMem = true
		}
	}
	if len(cols) >= 6 {
		if v, ok := parseOptFloat(cols[5]); ok {
			g.TempC = v
			g.HasTemp = true
		}
	}
	if len(cols) >= 7 {
		if v, ok := parseOptFloat(cols[6]); ok {
			g.PowerW = v
			g.HasPower = true
		}
	}
	if len(cols) >= 8 {
		if v, ok := parseOptFloat(cols[7]); ok {
			g.PowerLimitW = v
		}
	}
	return g, true
}

func formatDebugSummary(s Snapshot) string {
	return fmt.Sprintf("cpu=%.1f%% mem=%.1f%% gpus=%d nets=%d disks=%d procs=%d",
		s.CPU.TotalPct, s.Mem.UsedPct, len(s.GPUs), len(s.Nets), len(s.Disks), len(s.Procs))
}
