//go:build windows

package workspace

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

type comGUID struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

var (
	// IID_IDXGIFactory1 = {770aae78-f26f-4dba-a829-253c83d1b387}
	iidIDXGIFactory1 = comGUID{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	// IID_IDXGIDevice = {54ec77fa-1377-44e6-8c32-88fd5f44c84c}
	iidIDXGIDevice = comGUID{0x54ec77fa, 0x1377, 0x44e6, [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	// IID_IDXGIAdapter1 = {29038f61-3839-4626-91fd-086879011a05}
	iidIDXGIAdapter1 = comGUID{0x29038f61, 0x3839, 0x4626, [8]byte{0x91, 0xfd, 0x08, 0x68, 0x79, 0x01, 0x1a, 0x05}}

	procGetSystemDirectoryW = k32MemDLL.NewProc("GetSystemDirectoryW")
)

// dxgiAdapterDesc1 matches Win32 DXGI_ADAPTER_DESC1 (312 bytes on 64-bit Windows).
type dxgiAdapterDesc1 struct {
	Description           [128]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLuidLow        uint32
	AdapterLuidHigh       int32
	Flags                 uint32
}

const (
	dxgiAdapterFlagSoftware = 2
	msBasicRenderVendorID   = 0x1414
	msBasicRenderDeviceID   = 0x008c

	d3dDriverTypeHardware        = 1
	d3d11CreateDeviceBgraSupport = 0x20
	d3d11SDKVersion              = 7
)

func systemDir() string {
	var buf [260]uint16
	n, _, _ := procGetSystemDirectoryW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || uint32(n) >= uint32(len(buf)) {
		return `C:\Windows\System32`
	}
	return syscall.UTF16ToString(buf[:n])
}

func systemDLL(name string) *syscall.LazyDLL {
	return syscall.NewLazyDLL(filepath.Join(systemDir(), name))
}

type comObj struct {
	vtbl *[16]uintptr
}

func comCall(obj *comObj, slot int, args ...uintptr) uintptr {
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, uintptr(unsafe.Pointer(obj)))
	callArgs = append(callArgs, args...)
	r, _, _ := syscall.SyscallN(obj.vtbl[slot], callArgs...)
	return r
}

func isSoftwareAdapter(d *dxgiAdapterDesc1) bool {
	return d.Flags&dxgiAdapterFlagSoftware != 0 ||
		(d.VendorID == msBasicRenderVendorID && d.DeviceID == msBasicRenderDeviceID)
}

func utf16FixedToString(buf []uint16) string {
	for i, v := range buf {
		if v == 0 {
			return syscall.UTF16ToString(buf[:i])
		}
	}
	return syscall.UTF16ToString(buf)
}

// ProbeHardwareGPU checks whether a real hardware D3D11 GPU is available without
// falling back to WARP software rendering. It returns ok=false when only software
// adapters exist or when hardware D3D11 device creation fails.
func ProbeHardwareGPU() (ok bool, adapterName string) {
	// Step A: zero-D3D11 DXGI pre-check so software-only machines never load d3d11.dll.
	dxgiDLL := systemDLL("dxgi.dll")
	if err := dxgiDLL.Load(); err != nil {
		return false, ""
	}
	procCreateDXGIFactory1 := dxgiDLL.NewProc("CreateDXGIFactory1")
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return false, ""
	}
	var factory *comObj
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&iidIDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(uint32(hr)) < 0 || factory == nil {
		return false, ""
	}
	defer comCall(factory, 2) // Release

	var (
		hasHW       bool
		hwCandidate string
		firstName   string
	)
	for i := uint32(0); ; i++ {
		var adapter *comObj
		hr = comCall(factory, 12, uintptr(i), uintptr(unsafe.Pointer(&adapter))) // EnumAdapters1
		if int32(uint32(hr)) < 0 || adapter == nil {
			break
		}
		var desc dxgiAdapterDesc1
		dhr := comCall(adapter, 10, uintptr(unsafe.Pointer(&desc))) // GetDesc1
		comCall(adapter, 2)                                         // Release
		if int32(uint32(dhr)) < 0 {
			continue
		}
		name := utf16FixedToString(desc.Description[:])
		if firstName == "" {
			firstName = name
		}
		if !isSoftwareAdapter(&desc) {
			hasHW = true
			hwCandidate = name
			break
		}
	}
	if !hasHW {
		return false, firstName
	}

	// Step B: verify a real hardware D3D11 device can be created (never pass WARP).
	// VM virtual adapters sometimes omit DXGI_ADAPTER_FLAG_SOFTWARE.
	d3d11DLL := systemDLL("d3d11.dll")
	if err := d3d11DLL.Load(); err != nil {
		return false, hwCandidate
	}
	procD3D11CreateDevice := d3d11DLL.NewProc("D3D11CreateDevice")
	if err := procD3D11CreateDevice.Find(); err != nil {
		return false, hwCandidate
	}
	levels := [3]uint32{0xb000, 0xa100, 0xa000} // FL 11_0, 10_1, 10_0
	var (
		dev   *comObj
		level uint32
		ctx   *comObj
	)
	hr, _, _ = procD3D11CreateDevice.Call(
		0,
		d3dDriverTypeHardware,
		0,
		d3d11CreateDeviceBgraSupport,
		uintptr(unsafe.Pointer(&levels[0])),
		uintptr(len(levels)),
		d3d11SDKVersion,
		uintptr(unsafe.Pointer(&dev)),
		uintptr(unsafe.Pointer(&level)),
		uintptr(unsafe.Pointer(&ctx)),
	)
	if int32(uint32(hr)) < 0 || dev == nil || ctx == nil {
		return false, hwCandidate
	}
	defer comCall(ctx, 2) // Release
	defer comCall(dev, 2) // Release

	adapterName = hwCandidate
	var dxgiDev *comObj
	if hr = comCall(dev, 0, uintptr(unsafe.Pointer(&iidIDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDev))); int32(uint32(hr)) < 0 || dxgiDev == nil {
		if moduleLoaded("d3d10warp.dll") {
			return false, adapterName
		}
		return true, adapterName
	}
	defer comCall(dxgiDev, 2)

	var adapter *comObj
	if hr = comCall(dxgiDev, 7, uintptr(unsafe.Pointer(&adapter))); int32(uint32(hr)) < 0 || adapter == nil { // GetAdapter
		if moduleLoaded("d3d10warp.dll") {
			return false, adapterName
		}
		return true, adapterName
	}
	defer comCall(adapter, 2)

	var adapter1 *comObj
	if hr = comCall(adapter, 0, uintptr(unsafe.Pointer(&iidIDXGIAdapter1)), uintptr(unsafe.Pointer(&adapter1))); int32(uint32(hr)) < 0 || adapter1 == nil {
		if moduleLoaded("d3d10warp.dll") {
			return false, adapterName
		}
		return true, adapterName
	}
	defer comCall(adapter1, 2)

	var desc dxgiAdapterDesc1
	if hr = comCall(adapter1, 10, uintptr(unsafe.Pointer(&desc))); int32(uint32(hr)) >= 0 { // GetDesc1
		if n := utf16FixedToString(desc.Description[:]); n != "" {
			adapterName = n
		}
		if isSoftwareAdapter(&desc) || moduleLoaded("d3d10warp.dll") {
			return false, adapterName
		}
		return true, adapterName
	}
	if moduleLoaded("d3d10warp.dll") {
		return false, adapterName
	}
	return true, adapterName
}
