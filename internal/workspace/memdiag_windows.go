//go:build windows

package workspace

import (
	"os"
	"syscall"
	"unsafe"
)

type processMemoryCountersEx struct {
	cb                         uint32
	pageFaultCount             uint32
	peakWorkingSetSize         uintptr
	workingSetSize             uintptr
	quotaPeakPagedPoolUsage    uintptr
	quotaPagedPoolUsage        uintptr
	quotaPeakNonPagedPoolUsage uintptr
	quotaNonPagedPoolUsage     uintptr
	pagefileUsage              uintptr
	peakPagefileUsage          uintptr
	privateUsage               uintptr
}

var (
	psapiDLL                 = syscall.NewLazyDLL("psapi.dll")
	procGetProcessMemoryInfo = psapiDLL.NewProc("GetProcessMemoryInfo")
	k32MemDLL                = syscall.NewLazyDLL("kernel32.dll")
	procGetCurrentProcessMem = k32MemDLL.NewProc("GetCurrentProcess")
	procGetModuleHandleWMem  = k32MemDLL.NewProc("GetModuleHandleW")
)

func readProcessMemory() (workingSetBytes, privateBytes uint64) {
	h, _, _ := procGetCurrentProcessMem.Call()
	var pmc processMemoryCountersEx
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	ok, _, _ := procGetProcessMemoryInfo.Call(h, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb))
	if ok == 0 {
		return 0, 0
	}
	return uint64(pmc.workingSetSize), uint64(pmc.privateUsage)
}

func moduleLoaded(name string) bool {
	u16, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	h, _, _ := procGetModuleHandleWMem.Call(uintptr(unsafe.Pointer(u16)))
	return h != 0
}

func isWARPRendererLoaded() bool {
	return moduleLoaded("d3d10warp.dll")
}

func isD3D11Loaded() bool {
	return moduleLoaded("d3d11.dll")
}

func detectRendererMode() string {
	if os.Getenv("MYGO_GPU") == "0" {
		return "cpu"
	}
	if m, _ := getResolvedRenderer(); m != "" {
		return m
	}
	if isWARPRendererLoaded() {
		return "warp"
	}
	if !isD3D11Loaded() {
		return "cpu"
	}
	return "gpu"
}
