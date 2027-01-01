//go:build !windows

package agentproto

// ResolveWindowsShim is a no-op outside Windows.
func ResolveWindowsShim(bin string, args []string) (exe string, resolvedArgs []string, ok bool) {
	return "", nil, false
}
