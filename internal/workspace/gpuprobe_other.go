//go:build !windows

package workspace

// ProbeHardwareGPU reports whether a hardware GPU is available on non-Windows platforms.
func ProbeHardwareGPU() (ok bool, adapterName string) {
	return true, ""
}
