//go:build !windows

package cli

// AttachConsoleIfCLI is a no-op outside Windows GUI-subsystem builds.
func AttachConsoleIfCLI() {}
