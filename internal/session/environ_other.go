//go:build !windows

package session

// freshEnv is the environment to start a shell with. Elsewhere the
// variables a shell should get are the ones the session manager gave
// this process; there is no second store to re-read.
func freshEnv() []string { return inheritedEnv() }
