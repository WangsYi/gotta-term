//go:build !windows

package fonts

// PlatformUIFallback is the platform UI fallback stack on non-Windows hosts.
const PlatformUIFallback = "system-ui, sans-serif"

// DefaultUIFamily is the default UI font stack on non-Windows hosts.
const DefaultUIFamily = UIPrimary + ", " + PlatformUIFallback
