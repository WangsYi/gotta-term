//go:build windows

package session

import (
	"syscall"
	"unsafe"
)

// The environment a new shell starts with is normally the copy this
// process was launched with. Windows tells a running program that
// someone edited the environment (WM_SETTINGCHANGE) but hands it nothing
// to read, so a window that has been open since before the edit keeps
// handing every new tab the stale PATH and the variable that was deleted.
// Each shell therefore asks the registry — the store the Settings panel
// and `setx` both write — what the variables are now.
const (
	machineEnvKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
	userEnvKey    = `Environment`
)

var (
	advapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW = advapi32.NewProc("RegOpenKeyExW")
	procRegCloseKey   = advapi32.NewProc("RegCloseKey")
	procRegEnumValueW = advapi32.NewProc("RegEnumValueW")
)

const (
	errMoreData      = 234 // a buffer was too small for this value
	errNoMoreItems   = 259 // the key is enumerated
	initialNameChars = 256
	initialDataBytes = 64 * 1024 // a system PATH plus whatever drivers add
)

// freshEnv is the environment to start a shell with: the registry's
// current variables over what this process inherited.
func freshEnv() []string {
	return buildEnv(inheritedEnv(),
		registryEnv(syscall.HKEY_LOCAL_MACHINE, machineEnvKey),
		registryEnv(syscall.HKEY_CURRENT_USER, userEnvKey))
}

// registryEnv lists a key's string values. A key that cannot be opened —
// a locked-down machine, a hive still loading — reads as none, and
// buildEnv then answers with the inherited environment: a failed read
// must never leave a shell without a PATH.
func registryEnv(root uintptr, path string) []envVar {
	sub, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var key syscall.Handle
	if ret, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(sub)), 0,
		syscall.KEY_READ, uintptr(unsafe.Pointer(&key))); ret != 0 {
		return nil
	}
	defer procRegCloseKey.Call(uintptr(key))

	name := make([]uint16, initialNameChars)
	data := make([]uint16, initialDataBytes/2)
	var out []envVar
	for i := uint32(0); ; i++ {
		var kind uint32
		var nameLen, dataLen, ret uintptr
		for tries := 0; ; tries++ {
			nameLen, dataLen = uintptr(len(name)), uintptr(len(data))*2
			ret, _, _ = procRegEnumValueW.Call(uintptr(key), uintptr(i),
				uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&nameLen)), 0,
				uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&dataLen)))
			if ret != errMoreData || tries >= 4 {
				break
			}
			// The answer says how much room the value really wants.
			name = make([]uint16, nameLen+2)
			data = make([]uint16, dataLen/2+2)
		}
		if ret == errNoMoreItems {
			return out
		}
		if ret != 0 {
			continue // one unreadable value is not a reason to lose the rest
		}
		if kind != syscall.REG_SZ && kind != syscall.REG_EXPAND_SZ {
			continue // REG_DWORD/REG_BINARY bookkeeping is not an environment
		}
		out = append(out, envVar{
			Name:   syscall.UTF16ToString(name[:nameLen]),
			Value:  syscall.UTF16ToString(data[:dataLen/2]),
			Expand: kind == syscall.REG_EXPAND_SZ,
		})
	}
}
