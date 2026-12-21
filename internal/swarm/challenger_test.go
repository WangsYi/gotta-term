package swarm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/mcphub"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		hideCmdWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "core.autocrlf", "false")
	run("config", "user.email", "test@gotta.dev")
	run("config", "user.name", "Gotta Test")
	if err := os.WriteFile(filepath.Join(repo, "shared.txt"), []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "shared.txt")
	run("commit", "-m", "init")
	return repo
}

func startMockPiTransport(t *testing.T) agentproto.Transport {
	t.Helper()
	pp := agentproto.NewPipePair()
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		enc := json.NewEncoder(pp.ServerWriter)
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ, _ := cmd["type"].(string)
			id, _ := cmd["id"].(string)
			switch typ {
			case "get_state":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-ch"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
				_ = enc.Encode(map[string]any{"type": "agent_start"})
				_ = enc.Encode(map[string]any{"type": "agent_end"})
			}
		}
	}()
	return pp.Client
}

func TestChallenger_SwarmConcurrentSpawnAndKill(t *testing.T) {
	mgr := NewManager(nil)
	sw := mgr.CreateSwarm("Concurrent workers", t.TempDir(), "local", false)

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	names := make(chan string, n)
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := startMockPiTransport(t)
			ms, err := mgr.SpawnMemberWithTransport(context.Background(), sw.ID, SpawnReq{
				Name:    fmt.Sprintf("w-%d", i),
				AgentID: "pi",
				Brief:   "run",
			}, tr)
			if err != nil {
				errs <- err
				return
			}
			names <- ms.ID
			_ = mgr.PostMessage(sw.ID, "coordinator", ms.Name, "ping")
			_ = mgr.StopMember(sw.ID, ms.ID)
		}()
	}
	wg.Wait()
	close(errs)
	close(names)

	for err := range errs {
		t.Fatalf("concurrent spawn/stop error: %v", err)
	}
	sn, ok := mgr.GetSnapshot(sw.ID)
	if !ok || len(sn.Members) != n {
		t.Fatalf("members = %d, want %d", len(sn.Members), n)
	}
	if got := mgr.ActiveWorkerCount(); got != 0 {
		t.Fatalf("ActiveWorkerCount after stopping all = %d, want 0", got)
	}
}

func TestChallenger_SwarmConcurrentUnnamedSpawnCollision(t *testing.T) {
	repo := initTestRepo(t)
	mgr := NewManager(nil)
	sw := mgr.CreateSwarm("Unnamed collision", repo, "local", true)
	defer mgr.Close()

	const n = 4
	var wg sync.WaitGroup
	errs := make(chan error, n)
	members := make(chan MemberSnapshot, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr := startMockPiTransport(t)
			ms, err := mgr.SpawnMemberWithTransport(context.Background(), sw.ID, SpawnReq{
				Name:     "", // unnamed: defaults to worker-<len+1>
				AgentID:  "pi",
				Worktree: true,
			}, tr)
			if err != nil {
				errs <- err
				return
			}
			members <- ms
		}()
	}
	wg.Wait()
	close(errs)
	close(members)

	var errList []error
	for e := range errs {
		errList = append(errList, e)
	}
	seenNames := map[string]int{}
	seenPaths := map[string]int{}
	for m := range members {
		seenNames[m.Name]++
		seenPaths[m.WorktreePath]++
	}
	t.Logf("concurrent unnamed spawns: errs=%v names=%v paths=%v", errList, seenNames, seenPaths)
	if len(errList) > 0 {
		t.Errorf("concurrent unnamed SpawnMember failed with worktree race: %v", errList)
	}
	for name, cnt := range seenNames {
		if cnt > 1 {
			t.Errorf("duplicate member name %q assigned %d times concurrently", name, cnt)
		}
	}
	for wt, cnt := range seenPaths {
		if cnt > 1 {
			t.Errorf("duplicate worktree path %q assigned %d times concurrently", wt, cnt)
		}
	}
}

func TestChallenger_SwarmDirtyWorktreeMergeConflictLeavesCleanRepoOrFails(t *testing.T) {
	repo := initTestRepo(t)
	mgr := NewManager(nil)
	sw := mgr.CreateSwarm("Conflict test", repo, "local", true)

	wt1, br1, err := CreateWorktree(repo, sw.ID, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	wt2, br2, err := CreateWorktree(repo, sw.ID, "beta")
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.swarms[sw.ID].members = append(mgr.swarms[sw.ID].members,
		&member{id: "mb-1", name: "alpha", cwd: wt1, worktreePath: wt1, worktreeBranch: br1, state: agentproto.StateDone},
		&member{id: "mb-2", name: "beta", cwd: wt2, worktreePath: wt2, worktreeBranch: br2, state: agentproto.StateDone},
	)
	mgr.mu.Unlock()

	runIn := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		hideCmdWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	// Main repo modifies shared.txt.
	_ = os.WriteFile(filepath.Join(repo, "shared.txt"), []byte("main-change\n"), 0o644)
	runIn(repo, "add", "shared.txt")
	runIn(repo, "commit", "-m", "main edit")

	// Worker alpha modifies the same line -> merge conflict!
	_ = os.WriteFile(filepath.Join(wt1, "shared.txt"), []byte("alpha-change\n"), 0o644)
	runIn(wt1, "add", "shared.txt")
	runIn(wt1, "commit", "-m", "alpha edit")

	// Worker beta modifies an unrelated file -> should merge cleanly!
	_ = os.WriteFile(filepath.Join(wt2, "beta.txt"), []byte("beta-ok\n"), 0o644)
	runIn(wt2, "add", "beta.txt")
	runIn(wt2, "commit", "-m", "beta edit")

	_, mergeErr1 := mgr.MergeMember(sw.ID, "mb-1")
	if mergeErr1 == nil {
		t.Fatalf("expected conflict error merging alpha")
	}

	// Probe whether repoDir was left in unmerged MERGING state blocking beta's clean merge!
	_, mergeErr2 := mgr.MergeMember(sw.ID, "mb-2")
	if mergeErr2 != nil {
		t.Errorf("failed conflict merge left repo dirty, blocking clean MergeMember(beta): %v", mergeErr2)
	}
}

func TestChallenger_SwarmWorktreeCleanupOnSpawnFailure(t *testing.T) {
	repo := initTestRepo(t)
	hub := mcphub.NewServer(nil)
	if err := hub.Start(); err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	mgr := NewManager(hub)
	sw := mgr.CreateSwarm("Failure cleanup", repo, "local", true)

	// Closed/dead pipe causes NewSessionWithTransport handshake to fail immediately.
	pp := agentproto.NewPipePair()
	_ = pp.ServerWriter.Close()
	_ = pp.ServerReader.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := mgr.SpawnMemberWithTransport(ctx, sw.ID, SpawnReq{
		Name:     "doomed",
		AgentID:  "pi",
		Worktree: true,
	}, pp.Client)
	if err == nil {
		t.Fatalf("expected SpawnMemberWithTransport to fail on closed pipe")
	}

	// Worktree directory should have been cleaned up on spawn failure.
	wtExpected := filepath.Join(repo, ".gotta-worktrees", sanitizeRefPart(sw.ID), "doomed")
	if _, statErr := os.Stat(wtExpected); !os.IsNotExist(statErr) {
		t.Errorf("expected worktree %q cleaned up after spawn failure, statErr=%v", wtExpected, statErr)
	}
	// No member should be registered.
	sn, _ := mgr.GetSnapshot(sw.ID)
	if len(sn.Members) != 0 {
		t.Errorf("expected 0 members after failed spawn, got %d", len(sn.Members))
	}
}
