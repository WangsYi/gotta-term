//go:build windows

package voice

import (
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL              = syscall.NewLazyDLL("kernel32.dll")
	procSleep                = kernel32DLL.NewProc("Sleep")
	bthPropsDLL              = syscall.NewLazyDLL("bluetoothapis.dll")
	procBthFindFirstDev      = bthPropsDLL.NewProc("BluetoothFindFirstDevice")
	procBthFindNextDev       = bthPropsDLL.NewProc("BluetoothFindNextDevice")
	procBthFindDevClose      = bthPropsDLL.NewProc("BluetoothFindDeviceClose")
	setupAPIDLL              = syscall.NewLazyDLL("setupapi.dll")
	procSetupDiGetClassDevsW = setupAPIDLL.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDevInfo   = setupAPIDLL.NewProc("SetupDiEnumDeviceInfo")
	procSetupDiEnumIfaces    = setupAPIDLL.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetIfaceDetW  = setupAPIDLL.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiGetInstIDW    = setupAPIDLL.NewProc("SetupDiGetDeviceInstanceIdW")
	procSetupDiDestroyList   = setupAPIDLL.NewProc("SetupDiDestroyDeviceInfoList")
	cfgMgr32DLL              = syscall.NewLazyDLL("cfgmgr32.dll")
	procCMGetParent          = cfgMgr32DLL.NewProc("CM_Get_Parent")
	procCMGetDevNodePropW    = cfgMgr32DLL.NewProc("CM_Get_DevNode_PropertyW")
)

const (
	createNoWindow       = 0x08000000
	bthMaxNameSize       = 248
	digcfPresent         = 0x00000002
	digcfAllClasses      = 0x00000004
	digcfDeviceInterface = 0x00000010
	devPropTypeByte      = 3
	devPropTypeBoolean   = 17
	devPropTypeString    = 18
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type devPropKey struct {
	fmtid winGUID
	pid   uint32
}

type spDevInfoData struct {
	cbSize    uint32
	classGUID winGUID
	devInst   uint32
	reserved  uintptr
}

type spDeviceInterfaceData struct {
	cbSize             uint32
	interfaceClassGUID winGUID
	flags              uint32
	reserved           uintptr
}

var (
	// {AB5E0001-5A21-4F05-BC7D-AF01F617B664} — Google Android TV Voice over BLE (ATVV).
	atvvServiceGUID = winGUID{0xAB5E0001, 0x5A21, 0x4F05, [8]byte{0xBC, 0x7D, 0xAF, 0x01, 0xF6, 0x17, 0xB6, 0x64}}

	// DEVPKEY_Device_FriendlyName
	devKeyFriendlyName = devPropKey{
		fmtid: winGUID{0xA45C254E, 0xDF1C, 0x4EFD, [8]byte{0x80, 0x20, 0x67, 0xD1, 0x46, 0xA8, 0x50, 0xE0}},
		pid:   14,
	}
	// DEVPKEY_Device_IsConnected
	devKeyIsConnected = devPropKey{
		fmtid: winGUID{0x83DA6326, 0x97A6, 0x4088, [8]byte{0x94, 0x53, 0xA1, 0x92, 0x3F, 0x57, 0x3B, 0x29}},
		pid:   15,
	}
	// DEVPKEY_Bluetooth_Battery
	devKeyBattery = devPropKey{
		fmtid: winGUID{0x104EA319, 0x6EE2, 0x4701, [8]byte{0xBD, 0x47, 0x8D, 0xDB, 0xF4, 0x25, 0xBB, 0xE5}},
		pid:   2,
	}
)

type btDeviceSearchParams struct {
	dwSize               uint32
	fReturnAuthenticated int32
	fReturnRemembered    int32
	fReturnUnknown       int32
	fReturnConnected     int32
	fIssueInquiry        int32
	cTimeoutMultiplier   byte
	_                    [7]byte // pad to align HANDLE
	hRadio               uintptr
}

type btSystemTime struct {
	wYear, wMonth, wDayOfWeek, wDay, wHour, wMinute, wSecond, wMilliseconds uint16
}

type btDeviceInfo struct {
	dwSize          uint32
	_               uint32
	address         uint64
	ulClassofDevice uint32
	fConnected      int32
	fRemembered     int32
	fAuthenticated  int32
	stLastSeen      btSystemTime
	stLastUsed      btSystemTime
	szName          [bthMaxNameSize]uint16
}

func sleepMillis(ms uint32) {
	_, _, _ = procSleep.Call(uintptr(ms))
}

func hideConsoleWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	cmd.SysProcAttr.HideWindow = true
}

func cmReadStringProp(devInst uint32, key *devPropKey) string {
	var propType uint32
	var size uint32
	procCMGetDevNodePropW.Call(uintptr(devInst), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&propType)), 0, uintptr(unsafe.Pointer(&size)), 0)
	if size == 0 || propType != devPropTypeString || size > 4096 {
		return ""
	}
	buf := make([]byte, size)
	cr, _, _ := procCMGetDevNodePropW.Call(uintptr(devInst), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&propType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if cr != 0 || size < 2 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[0])), size/2)
	return strings.TrimSpace(syscall.UTF16ToString(u16))
}

func cmReadBoolProp(devInst uint32, key *devPropKey) (val, ok bool) {
	var propType uint32
	var b byte
	size := uint32(1)
	cr, _, _ := procCMGetDevNodePropW.Call(uintptr(devInst), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&propType)), uintptr(unsafe.Pointer(&b)), uintptr(unsafe.Pointer(&size)), 0)
	if cr != 0 || propType != devPropTypeBoolean {
		return false, false
	}
	return b != 0, true
}

func cmReadByteProp(devInst uint32, key *devPropKey) (int, bool) {
	var propType uint32
	var b byte
	size := uint32(1)
	cr, _, _ := procCMGetDevNodePropW.Call(uintptr(devInst), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&propType)), uintptr(unsafe.Pointer(&b)), uintptr(unsafe.Pointer(&size)), 0)
	if cr != 0 || propType != devPropTypeByte {
		return 0, false
	}
	return int(b), true
}

func setupDevInstanceID(hDevInfo uintptr, devData *spDevInfoData) string {
	var req uint32
	procSetupDiGetInstIDW.Call(hDevInfo, uintptr(unsafe.Pointer(devData)), 0, 0, uintptr(unsafe.Pointer(&req)))
	if req == 0 || req > 2048 {
		return ""
	}
	buf := make([]uint16, req)
	ok, _, _ := procSetupDiGetInstIDW.Call(hDevInfo, uintptr(unsafe.Pointer(devData)), uintptr(unsafe.Pointer(&buf[0])), uintptr(req), 0)
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func setupIfaceDevicePath(hDevInfo uintptr, ifData *spDeviceInterfaceData, devData *spDevInfoData) string {
	var reqSize uint32
	procSetupDiGetIfaceDetW.Call(hDevInfo, uintptr(unsafe.Pointer(ifData)), 0, 0, uintptr(unsafe.Pointer(&reqSize)), uintptr(unsafe.Pointer(devData)))
	if reqSize <= 4 || reqSize > 4096 {
		return ""
	}
	buf := make([]byte, reqSize)
	// SP_DEVICE_INTERFACE_DETAIL_DATA_W cbSize on amd64 is 8 (DWORD + WCHAR[1] aligned).
	cb := uint32(8)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		cb = 6
	}
	*(*uint32)(unsafe.Pointer(&buf[0])) = cb
	ok, _, _ := procSetupDiGetIfaceDetW.Call(hDevInfo, uintptr(unsafe.Pointer(ifData)), uintptr(unsafe.Pointer(&buf[0])), uintptr(reqSize), 0, uintptr(unsafe.Pointer(devData)))
	if ok == 0 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[4])), (reqSize-4)/2)
	return syscall.UTF16ToString(u16)
}

func probeATVVInterface() (RemoteStatus, bool) {
	hDevInfo, _, _ := procSetupDiGetClassDevsW.Call(uintptr(unsafe.Pointer(&atvvServiceGUID)), 0, 0, digcfPresent|digcfDeviceInterface)
	if hDevInfo == ^uintptr(0) {
		return RemoteStatus{}, false
	}
	defer procSetupDiDestroyList.Call(hDevInfo)

	for idx := uint32(0); idx < 64; idx++ {
		var ifData spDeviceInterfaceData
		ifData.cbSize = uint32(unsafe.Sizeof(ifData))
		ok, _, _ := procSetupDiEnumIfaces.Call(hDevInfo, 0, uintptr(unsafe.Pointer(&atvvServiceGUID)), uintptr(idx), uintptr(unsafe.Pointer(&ifData)))
		if ok == 0 {
			break
		}
		var devData spDevInfoData
		devData.cbSize = uint32(unsafe.Sizeof(devData))
		devPath := setupIfaceDevicePath(hDevInfo, &ifData, &devData)
		if devPath == "" {
			continue
		}
		instID := setupDevInstanceID(hDevInfo, &devData)
		targetNode := devData.devInst
		var parentNode uint32
		if cr, _, _ := procCMGetParent.Call(uintptr(unsafe.Pointer(&parentNode)), uintptr(devData.devInst), 0); cr == 0 && parentNode != 0 {
			targetNode = parentNode
		}
		name := cmReadStringProp(targetNode, &devKeyFriendlyName)
		if name == "" {
			name = cmReadStringProp(devData.devInst, &devKeyFriendlyName)
		}
		connected, connOK := cmReadBoolProp(targetNode, &devKeyIsConnected)
		if !connOK {
			connected, _ = cmReadBoolProp(devData.devInst, &devKeyIsConnected)
		}
		battery, _ := cmReadByteProp(targetNode, &devKeyBattery)
		if name == "" {
			name = "小米蓝牙语音遥控器"
		}
		// Any ATVV interface matching Xiaomi name/VID/PID (or sole ATVV device) counts.
		if isRC003Device(name, instID) || isRC003Device(name, devPath) {
			return RemoteStatus{
				Paired:    true,
				Connected: connected,
				Name:      name,
				Battery:   battery,
				ATVVPath:  devPath,
				Detail:    formatRC003Detail(connected, true, battery),
			}, true
		}
	}
	return RemoteStatus{}, false
}

func probeBTHLEDevices() (RemoteStatus, bool) {
	enumPtr, err := syscall.UTF16PtrFromString("BTHLE")
	if err != nil {
		return RemoteStatus{}, false
	}
	hDevInfo, _, _ := procSetupDiGetClassDevsW.Call(0, uintptr(unsafe.Pointer(enumPtr)), 0, digcfPresent|digcfAllClasses)
	if hDevInfo == ^uintptr(0) {
		return RemoteStatus{}, false
	}
	defer procSetupDiDestroyList.Call(hDevInfo)

	for idx := uint32(0); idx < 256; idx++ {
		var devData spDevInfoData
		devData.cbSize = uint32(unsafe.Sizeof(devData))
		ok, _, _ := procSetupDiEnumDevInfo.Call(hDevInfo, uintptr(idx), uintptr(unsafe.Pointer(&devData)))
		if ok == 0 {
			break
		}
		instID := setupDevInstanceID(hDevInfo, &devData)
		name := cmReadStringProp(devData.devInst, &devKeyFriendlyName)
		if !isRC003Device(name, instID) {
			continue
		}
		connected, _ := cmReadBoolProp(devData.devInst, &devKeyIsConnected)
		battery, _ := cmReadByteProp(devData.devInst, &devKeyBattery)
		if name == "" {
			name = "小米蓝牙语音遥控器"
		}
		return RemoteStatus{
			Paired:    true,
			Connected: connected,
			Name:      name,
			Battery:   battery,
			Detail:    formatRC003Detail(connected, false, battery),
		}, true
	}
	return RemoteStatus{}, false
}

// ProbeRC003 checks Windows BLE (ATVV GATT interface + BTHLE devnodes) first,
// then falls back to Classic Bluetooth via bluetoothapis.dll (pure Go, no cgo).
func ProbeRC003() RemoteStatus {
	if st, ok := probeATVVInterface(); ok {
		return st
	}
	if st, ok := probeBTHLEDevices(); ok {
		return st
	}

	params := btDeviceSearchParams{
		fReturnAuthenticated: 1,
		fReturnRemembered:    1,
		fReturnConnected:     1,
	}
	params.dwSize = uint32(unsafe.Sizeof(params))

	var info btDeviceInfo
	info.dwSize = uint32(unsafe.Sizeof(info))

	h, _, _ := procBthFindFirstDev.Call(uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&info)))
	if h == 0 {
		return RemoteStatus{Detail: "未检测到已配对的小米遥控器 2 Pro（请在 Windows 蓝牙中同时长按 [主页]+[菜单] 配对）"}
	}
	defer procBthFindDevClose.Call(h)

	for {
		name := syscall.UTF16ToString(info.szName[:])
		if isRC003Device(name, "") {
			conn := info.fConnected != 0
			return RemoteStatus{
				Paired:    true,
				Connected: conn,
				Name:      name,
				Detail:    formatRC003Detail(conn, false, 0),
			}
		}
		info.dwSize = uint32(unsafe.Sizeof(info))
		r, _, _ := procBthFindNextDev.Call(h, uintptr(unsafe.Pointer(&info)))
		if r == 0 {
			break
		}
	}
	return RemoteStatus{Detail: "未检测到已配对的小米遥控器 2 Pro（长按 [主页]+[菜单] 配对后重试）"}
}
