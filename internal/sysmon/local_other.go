//go:build !windows

package sysmon

import (
	"context"
	"os/exec"
	"time"
)

func hideWindow(_ *exec.Cmd) {}

// CollectLocal gathers a local POSIX performance snapshot via sh.
func CollectLocal(ctx context.Context, prev *DeltaState) Snapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "sh", "-c", PosixCollectScript())
	out, err := cmd.Output()
	now := time.Now()
	if err != nil && len(out) == 0 {
		return Snapshot{TargetID: "local", CollectedAt: now, Err: err.Error()}
	}
	snap := ParsePosixOutput(string(out), now, prev)
	snap.TargetID = "local"
	return snap
}
