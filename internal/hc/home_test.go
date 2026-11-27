package hc

import (
	"os"
	"testing"
)

// A local core runs on this machine, so home is this account's folder:
// the answer a new terminal starts from.
func TestHomeIsTheLocalHome(t *testing.T) {
	want, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home: %v", err)
	}
	c := liveConn(t)
	if got := c.Home(); got != want {
		t.Fatalf("home = %q, want %q", got, want)
	}
}
