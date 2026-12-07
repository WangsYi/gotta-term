//go:build !windows

package hc

import "context"

// ProcessRedirectionTrustEnforced reports false on non-Windows platforms.
func ProcessRedirectionTrustEnforced(int) bool { return false }

// RedirectionTrustEnforced reports false on non-Windows platforms.
func RedirectionTrustEnforced() bool { return false }

// RelaunchCleanViaShell is a no-op on non-Windows platforms.
func RelaunchCleanViaShell() bool { return false }

func healLocalServerIfRedirectionTrust(context.Context, Options, string) {}
