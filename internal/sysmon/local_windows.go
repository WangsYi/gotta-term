//go:build windows

package sysmon

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modNtdll    = windows.NewLazySystemDLL("ntdll.dll")
	modIphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")
	modPsapi    = windows.NewLazySystemDLL("psapi.dll")

	procGetTickCount64         = modKernel32.NewProc("GetTickCount64")
	procGetSystemTimes         = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx   = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetLogicalDrives       = modKernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW          = modKernel32.NewProc("GetDriveTypeW")
	procGetDiskFreeSpaceExW    = modKernel32.NewProc("GetDiskFreeSpaceExW")
	procNtQuerySystemInfo      = modNtdll.NewProc("NtQuerySystemInformation")
	procGetIfTable2            = modIphlpapi.NewProc("GetIfTable2")
	procFreeMibTable           = modIphlpapi.NewProc("FreeMibTable")
	procGetProcessMemoryInfo   = modPsapi.NewProc("GetProcessMemoryInfo")

	nvidiaOnce sync.Once
	nvidiaPath string
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type systemProcessorPerfInfo struct {
	IdleTime       int64
	KernelTime     int64
	UserTime       int64
	DpcTime        int64
	InterruptTime  int64
	InterruptCount uint32
	_              uint32
}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               [16]byte
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 [16]byte
	ConnectionType              uint32
	_                           uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

type mibIfTable2 struct {
	NumEntries uint32
	_          uint32
	Table      [1]mibIfRow2
}

const (
	driveFixed            = 3
	ifTypeSoftwareLoopback = 24
	ifOperStatusUp        = 1
	sysProcPerfInfoClass  = 8
)

// CollectLocal gathers a local Windows performance snapshot using pure Win32
// syscalls (zero PowerShell/wmic flashes), plus optional hidden nvidia-smi.
func CollectLocal(ctx context.Context, prev *DeltaState) Snapshot {
	if prev == nil {
		prev = NewDeltaState()
	}
	now := time.Now()
	dt := now.Sub(prev.prevTime).Seconds()
	if prev.prevTime.IsZero() || dt <= 0 {
		dt = 0
	}

	host, _ := os.Hostname()
	snap := Snapshot{
		TargetID:    "local",
		Host:        host,
		OS:          "Windows",
		Arch:        runtime.GOARCH,
		CollectedAt: now,
	}

	// Uptime.
	if r, _, _ := procGetTickCount64.Call(); r > 0 {
		snap.UptimeSec = uint64(r) / 1000
	}

	// CPU cores & model.
	cores := runtime.NumCPU()
	snap.CPU.Cores = cores
	if prev.cpuModel == "" {
		prev.cpuModel = readWindowsCPUModel()
	}
	snap.CPU.Model = prev.cpuModel

	// Total CPU% via GetSystemTimes.
	var idleFT, kernelFT, userFT windows.Filetime
	hasTot := false
	var curTot cpuTick
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idleFT)),
		uintptr(unsafe.Pointer(&kernelFT)),
		uintptr(unsafe.Pointer(&userFT)),
	); r != 0 {
		idle := filetimeUint64(idleFT)
		kernel := filetimeUint64(kernelFT)
		user := filetimeUint64(userFT)
		sys := uint64(0)
		if kernel > idle {
			sys = kernel - idle
		}
		curTot = cpuTick{
			total: kernel + user,
			user:  user,
			sys:   sys,
			idle:  idle,
		}
		hasTot = true
		if prev.hasCPU {
			snap.CPU.TotalPct, snap.CPU.UserPct, snap.CPU.SysPct, _ = diffCPUTick(prev.cpuTotal, curTot)
		}
	}

	// Per-core CPU% via NtQuerySystemInformation(SystemProcessorPerformanceInformation).
	if coreTicks := queryPerCoreTicks(cores); len(coreTicks) > 0 {
		snap.CPU.Cores = len(coreTicks)
		if prev.hasCPU && len(prev.cpuCores) == len(coreTicks) {
			snap.CPU.PerCore = make([]float64, len(coreTicks))
			for i := range coreTicks {
				pct, _, _, _ := diffCPUTick(prev.cpuCores[i], coreTicks[i])
				snap.CPU.PerCore[i] = pct
			}
		} else {
			snap.CPU.PerCore = make([]float64, len(coreTicks))
		}
		prev.cpuCores = coreTicks
	}
	if hasTot {
		prev.cpuTotal = curTot
		prev.hasCPU = true
	}

	// Memory & pagefile/swap via GlobalMemoryStatusEx.
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r != 0 && ms.TotalPhys > 0 {
		snap.Mem.TotalBytes = ms.TotalPhys
		snap.Mem.AvailBytes = ms.AvailPhys
		if ms.TotalPhys > ms.AvailPhys {
			snap.Mem.UsedBytes = ms.TotalPhys - ms.AvailPhys
		}
		snap.Mem.UsedPct = clampPct(float64(snap.Mem.UsedBytes) / float64(ms.TotalPhys) * 100)
		// PageFile totals include physical RAM; subtract TotalPhys for swap backing.
		if ms.TotalPageFile > ms.TotalPhys {
			swTot := ms.TotalPageFile - ms.TotalPhys
			var swUsed uint64
			totCommit := uint64(0)
			if ms.TotalPageFile > ms.AvailPageFile {
				totCommit = ms.TotalPageFile - ms.AvailPageFile
			}
			if totCommit > snap.Mem.UsedBytes {
				swUsed = totCommit - snap.Mem.UsedBytes
			}
			if swUsed > swTot {
				swUsed = swTot
			}
			snap.Mem.SwapTotalBytes = swTot
			snap.Mem.SwapUsedBytes = swUsed
			snap.Mem.SwapPct = clampPct(float64(swUsed) / float64(swTot) * 100)
		}
	}

	// Fixed disks.
	snap.Disks = collectWindowsDisks()

	// Network throughput via GetIfTable2 (64-bit counters).
	newNets := collectWindowsNet()
	var nets []NetStats
	for name, cur := range newNets {
		ns := NetStats{Iface: name, RxTotalBytes: cur.rx, TxTotalBytes: cur.tx}
		if prev.hasNet && dt > 0 {
			if old, ok := prev.nets[name]; ok {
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

	// Top processes via Toolhelp32 + GetProcessTimes + GetProcessMemoryInfo.
	procs, newProcTicks := collectWindowsProcs(prev, dt, max(snap.CPU.Cores, 1), snap.Mem.TotalBytes)
	snap.Procs = procs
	prev.procs = newProcTicks
	prev.hasProcs = true

	// Optional NVIDIA GPU via nvidia-smi (looked up once, hidden window).
	snap.GPUs = collectLocalNvidiaSMI(ctx)

	prev.prevTime = now
	return snap
}

func filetimeUint64(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func readWindowsCPUModel() string {
	var k windows.Handle
	sub, err := windows.UTF16PtrFromString(`HARDWARE\DESCRIPTION\System\CentralProcessor\0`)
	if err != nil {
		return ""
	}
	if err := windows.RegOpenKeyEx(windows.HKEY_LOCAL_MACHINE, sub, 0, windows.KEY_READ, &k); err != nil {
		return ""
	}
	defer windows.RegCloseKey(k)
	valName, _ := windows.UTF16PtrFromString("ProcessorNameString")
	var buf [256]uint16
	sz := uint32(len(buf) * 2)
	if err := windows.RegQueryValueEx(k, valName, nil, nil, (*byte)(unsafe.Pointer(&buf[0])), &sz); err != nil {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf[:sz/2]))
}

func queryPerCoreTicks(cores int) []cpuTick {
	if cores <= 0 {
		cores = 1
	}
	buf := make([]systemProcessorPerfInfo, cores)
	bufSize := uint32(len(buf)) * uint32(unsafe.Sizeof(buf[0]))
	var retLen uint32
	status, _, _ := procNtQuerySystemInfo.Call(
		sysProcPerfInfoClass,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(bufSize),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if status != 0 {
		return nil
	}
	n := int(retLen / uint32(unsafe.Sizeof(buf[0])))
	if n > len(buf) {
		n = len(buf)
	}
	out := make([]cpuTick, n)
	for i := 0; i < n; i++ {
		idle := uint64(max(int64(0), buf[i].IdleTime))
		kernel := uint64(max(int64(0), buf[i].KernelTime))
		user := uint64(max(int64(0), buf[i].UserTime))
		sys := uint64(0)
		if kernel > idle {
			sys = kernel - idle
		}
		out[i] = cpuTick{
			total: kernel + user,
			user:  user,
			sys:   sys,
			idle:  idle,
		}
	}
	return out
}

func collectWindowsDisks() []DiskStats {
	mask, _, _ := procGetLogicalDrives.Call()
	var disks []DiskStats
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		rootPtr, _ := windows.UTF16PtrFromString(root)
		dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
		if dt != driveFixed {
			continue
		}
		var freeAvail, total, totalFree uint64
		if r, _, _ := procGetDiskFreeSpaceExW.Call(
			uintptr(unsafe.Pointer(rootPtr)),
			uintptr(unsafe.Pointer(&freeAvail)),
			uintptr(unsafe.Pointer(&total)),
			uintptr(unsafe.Pointer(&totalFree)),
		); r == 0 || total == 0 {
			continue
		}
		used := uint64(0)
		if total > totalFree {
			used = total - totalFree
		}
		disks = append(disks, DiskStats{
			Mount:      string(rune('A'+i)) + ":",
			FS:         "NTFS",
			TotalBytes: total,
			UsedBytes:  used,
			FreeBytes:  freeAvail,
			UsedPct:    clampPct(float64(used) / float64(total) * 100),
		})
	}
	return disks
}

func collectWindowsNet() map[string]netTick {
	out := map[string]netTick{}
	var tbl *mibIfTable2
	if r, _, _ := procGetIfTable2.Call(uintptr(unsafe.Pointer(&tbl))); r != 0 || tbl == nil {
		return out
	}
	defer procFreeMibTable.Call(uintptr(unsafe.Pointer(tbl)))
	count := int(tbl.NumEntries)
	if count <= 0 || count > 256 {
		return out
	}
	rows := unsafe.Slice(&tbl.Table[0], count)
	for i := range rows {
		row := &rows[i]
		if row.Type == ifTypeSoftwareLoopback || row.OperStatus != ifOperStatusUp {
			continue
		}
		if row.InOctets == 0 && row.OutOctets == 0 {
			continue
		}
		name := strings.TrimSpace(windows.UTF16ToString(row.Alias[:]))
		if name == "" {
			name = strings.TrimSpace(windows.UTF16ToString(row.Description[:]))
		}
		if name == "" {
			continue
		}
		out[name] = netTick{rx: row.InOctets, tx: row.OutOctets}
	}
	return out
}

func collectWindowsProcs(prev *DeltaState, dt float64, cores int, memTotal uint64) ([]ProcStats, map[int]procTick) {
	newTicks := map[int]procTick{}
	hSnap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, newTicks
	}
	defer windows.CloseHandle(hSnap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(hSnap, &pe); err != nil {
		return nil, newTicks
	}

	var procs []ProcStats
	for {
		pid := int(pe.ProcessID)
		if pid > 0 {
			name := windows.UTF16ToString(pe.ExeFile[:])
			ps := ProcStats{PID: pid, Name: name, Command: name, State: "R"}
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID); err == nil {
				var cTime, eTime, kTime, uTime windows.Filetime
				if windows.GetProcessTimes(h, &cTime, &eTime, &kTime, &uTime) == nil {
					cpu := filetimeUint64(kTime) + filetimeUint64(uTime)
					newTicks[pid] = procTick{cpuTime: cpu}
					if prev.hasProcs && dt > 0 {
						if old, ok := prev.procs[pid]; ok && cpu >= old.cpuTime {
							// 100ns units -> seconds / wall-dt / cores * 100
							sec := float64(cpu-old.cpuTime) / 1e7
							ps.CPUPct = clampPct((sec / (dt * float64(cores))) * 100)
						}
					}
				}
				var pmc processMemoryCounters
				pmc.CB = uint32(unsafe.Sizeof(pmc))
				if r, _, _ := procGetProcessMemoryInfo.Call(
					uintptr(h),
					uintptr(unsafe.Pointer(&pmc)),
					uintptr(pmc.CB),
				); r != 0 {
					ps.RSSBytes = uint64(pmc.WorkingSetSize)
					if memTotal > 0 {
						ps.MemPct = clampPct(float64(ps.RSSBytes) / float64(memTotal) * 100)
					}
				}
				_ = windows.CloseHandle(h)
			}
			procs = append(procs, ps)
		}
		if err := windows.Process32Next(hSnap, &pe); err != nil {
			break
		}
	}

	sort.Slice(procs, func(i, j int) bool {
		if procs[i].CPUPct != procs[j].CPUPct {
			return procs[i].CPUPct > procs[j].CPUPct
		}
		return procs[i].RSSBytes > procs[j].RSSBytes
	})
	if len(procs) > 30 {
		procs = procs[:30]
	}
	return procs, newTicks
}

func collectLocalNvidiaSMI(ctx context.Context) []GPUStats {
	nvidiaOnce.Do(func() {
		if p, err := exec.LookPath("nvidia-smi"); err == nil {
			nvidiaPath = p
		}
	})
	if nvidiaPath == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, nvidiaPath,
		"--query-gpu=index,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,power.limit",
		"--format=csv,noheader,nounits",
	)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var gpus []GPUStats
	for _, ln := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		if g, ok := parseNvidiaSMILine(strings.TrimSpace(ln)); ok {
			gpus = append(gpus, g)
		}
	}
	return gpus
}
