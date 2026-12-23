//go:build windows

package voice

import (
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL         = syscall.NewLazyDLL("kernel32.dll")
	procSleep           = kernel32DLL.NewProc("Sleep")
	bthPropsDLL         = syscall.NewLazyDLL("bluetoothapis.dll")
	procBthFindFirstDev = bthPropsDLL.NewProc("BluetoothFindFirstDevice")
	procBthFindNextDev  = bthPropsDLL.NewProc("BluetoothFindNextDevice")
	procBthFindDevClose = bthPropsDLL.NewProc("BluetoothFindDeviceClose")
)

const (
	createNoWindow = 0x08000000
	bthMaxNameSize = 248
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

// ProbeRC003 checks Windows' remembered/connected Bluetooth devices via
// bluetoothapis.dll (pure Go, no cgo) to see whether a Xiaomi Remote 2 Pro
// (RC003) is paired or connected.
func ProbeRC003() RemoteStatus {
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
		low := strings.ToLower(name)
		if strings.Contains(low, "rc003") || strings.Contains(low, "xmrm") ||
			strings.Contains(low, "xiaomi") || strings.Contains(low, "mi rc") ||
			strings.Contains(name, "小米") {
			det := "已配对，等待 WinRT ATVV 音频桥接"
			if info.fConnected != 0 {
				det = "已连接（BLE ATVV 待真机联调）"
			}
			return RemoteStatus{
				Paired:    true,
				Connected: info.fConnected != 0,
				Name:      name,
				Detail:    det,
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
