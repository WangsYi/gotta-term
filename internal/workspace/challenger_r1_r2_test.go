package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

func TestChallengerR1ComposerRapidEnterPasteResumeEscapeAndSendBtn(t *testing.T) {
	testStore(t)
	origMode := settings.Current().Values().AgentWorkingSendMode
	t.Cleanup(func() {
		settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = origMode })
	})
	settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = "queue" })

	w := newWS(t)
	defer w.CloseSources()

	var gateMu sync.Mutex
	holdTurns := false
	releaseCh := make(chan struct{}, 32)

	pp := agentproto.NewPipePair()
	preset, _ := agentcli.FindPreset("pi")
	prompts := make(chan string, 16)
	steers := make(chan string, 16)

	go func() {
		br := bufio.NewReaderSize(pp.ServerReader, 64*1024)
		wr := &testJSONLineWriter{w: pp.ServerWriter}
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				var cmd map[string]any
				if json.Unmarshal(line, &cmd) == nil {
					typ, _ := cmd["type"].(string)
					id, _ := cmd["id"].(string)
					switch typ {
					case "get_state":
						_ = wr.write(map[string]any{
							"id": id, "type": "response", "command": "get_state", "success": true,
							"data": map[string]any{"sessionId": "pi-ch-1", "steeringMode": "all"},
						})
					case "get_available_models", "get_commands", "get_messages", "get_session_stats":
						_ = wr.write(map[string]any{
							"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{},
						})
					case "prompt":
						msg, _ := cmd["message"].(string)
						prompts <- msg
						_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
						_ = wr.write(map[string]any{"type": "agent_start"})
						gateMu.Lock()
						hold := holdTurns
						gateMu.Unlock()
						finish := func(m string) {
							_ = wr.write(map[string]any{
								"type": "message_update",
								"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "ok:" + m},
							})
							_ = wr.write(map[string]any{"type": "agent_end"})
						}
						if !hold {
							finish(msg)
						} else {
							go func(m string) {
								<-releaseCh
								finish(m)
							}(msg)
						}
					case "steer":
						msg, _ := cmd["message"].(string)
						steers <- msg
						_ = wr.write(map[string]any{"id": id, "type": "response", "command": "steer", "success": true})
					}
				}
			}
			if err != nil {
				break
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent: preset, TargetID: "local", Cwd: `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	pane.remoteSessions = []agentproto.SavedSession{
		{AgentID: "pi", SessionID: "s-res-1", TargetID: "local", Cwd: `E:\work\warp-go`, Title: "Saved One", UpdatedAt: time.Now()},
	}
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// 1. Multi-line paste (\r\n and \n) via Clipboard + Command("paste"), then Enter submit.
	origClip := agentClipRead
	agentClipRead = func(ui.Services) ([]string, []byte) { return nil, nil }
	t.Cleanup(func() { agentClipRead = origClip })
	tt.SetClipboard("alpha\r\nbeta\ngamma")
	tt.Command("paste")
	tt.Frame()
	if strings.Contains(pane.Prompt, "\r") {
		t.Logf("DIAGNOSTIC: pasted \\r\\n left CR in pane.Prompt=%q", pane.Prompt)
	}
	if !strings.Contains(pane.Prompt, "alpha") || !strings.Contains(pane.Prompt, "beta") || !strings.Contains(pane.Prompt, "gamma") {
		t.Fatalf("multiline paste missing lines: %q", pane.Prompt)
	}
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		if !strings.Contains(got, "alpha") || !strings.Contains(got, "gamma") {
			t.Fatalf("submitted pasted prompt = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pasted multiline prompt")
	}
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone }, "paste turn done")

	// 2. /resume -> Escape -> resume typing in composer.
	pane.wantFocus = true
	tt.Frame()
	tt.Type("/resume")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !pane.showResumePicker {
		t.Fatal("expected showResumePicker == true after /resume + Enter")
	}
	// Probe whether printable typing leaks into TextArea while resume picker is open.
	tt.Type("z")
	tt.Frame()
	if pane.Prompt != "" {
		t.Errorf("BUG R1-E: typing printable char while showResumePicker is open leaked %q into composer Prompt", pane.Prompt)
		pane.Prompt = ""
		tt.Frame()
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.showResumePicker {
		t.Fatal("expected Escape to close resume picker")
	}
	tt.Type("after resume escape")
	tt.Frame()
	if pane.Prompt != "after resume escape" {
		t.Fatalf("expected composer to resume typing after /resume -> Escape, got Prompt=%q", pane.Prompt)
	}
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		if got != "after resume escape" {
			t.Fatalf("post-escape prompt = %q, want 'after resume escape'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-escape prompt")
	}
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone }, "post-escape turn done")

	// 3. Send button click while promptComposing is true vs false.
	pane.wantFocus = true
	tt.Frame()
	tt.Type("committed ")
	tt.Compose("ni", 2)
	tt.Frame()
	if !pane.promptComposing {
		t.Fatal("expected promptComposing == true")
	}
	// Click Send button while IME composition is active (blur commits preedit and submits).
	if err := tt.Click(i18n.T("gotta.proto.send")); err != nil {
		t.Fatalf("click Send while composing: %v", err)
	}
	select {
	case got := <-prompts:
		if got != "committed ni" {
			t.Fatalf("Send click during composition submitted %q, want 'committed ni'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Send click during composition")
	}
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone }, "compose send done")

	// When prompt is empty and only IME composition is active, Send button stays inactive (does not submit).
	pane.wantFocus = true
	tt.Frame()
	tt.Compose("pre", 3)
	tt.Frame()
	if pane.Prompt != "" || !pane.promptComposing {
		t.Fatalf("expected empty committed Prompt with active preedit, got Prompt=%q composing=%v", pane.Prompt, pane.promptComposing)
	}
	if err := tt.Click(i18n.T("gotta.proto.send")); err == nil {
		select {
		case got := <-prompts:
			if got == "" {
				t.Errorf("Send click with only preedit submitted empty prompt")
			}
		default:
		}
	}
	pane.wantFocus = true
	tt.Frame()
	tt.Type("ok")
	tt.Key(0, ui.KeyEnter)
	select {
	case <-prompts:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for post-preedit prompt")
	}
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone }, "post-preedit turn done")

	// 4. Rapid repeated Enter submits while StateDone/Idle with held turns.
	gateMu.Lock()
	holdTurns = true
	gateMu.Unlock()

	pane.wantFocus = true
	tt.Frame()
	for round := 0; round < 5; round++ {
		waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone && len(sess.Snapshot().QueuedPrompts) == 0 }, "idle before rapid round")

		tt.Type("rapid-1")
		tt.Key(0, ui.KeyEnter)
		tt.Type("rapid-2")
		tt.Key(0, ui.KeyEnter)

		var firstGot string
		select {
		case firstGot = <-prompts:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for rapid-1")
		}
		if firstGot != "rapid-1" {
			t.Errorf("BUG R1-D (round %d): rapid repeated Enter reordered prompts: first dispatched %q instead of 'rapid-1'", round, firstGot)
			releaseCh <- struct{}{}
			releaseCh <- struct{}{}
			break
		}
		// Release rapid-1 so queued rapid-2 dispatches, then release rapid-2.
		releaseCh <- struct{}{}
		select {
		case secondGot := <-prompts:
			if secondGot != "rapid-2" {
				t.Errorf("rapid round %d second prompt = %q, want 'rapid-2'", round, secondGot)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for queued rapid-2")
		}
		releaseCh <- struct{}{}
	}
	gateMu.Lock()
	holdTurns = false
	gateMu.Unlock()
}

func TestChallengerR1NewSessionLaunchesPiWithMultilinePrompt(t *testing.T) {
	nodeExe, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	mockDir := t.TempDir()
	jsPath := filepath.Join(mockDir, "mock_pi_ml.js")
	cmdPath := filepath.Join(mockDir, "mock_pi_ml.cmd")
	promptLog := filepath.Join(mockDir, "prompts.log")
	_ = os.WriteFile(jsPath, []byte(`
const fs = require('fs');
const rl = require('readline').createInterface({ input: process.stdin });
rl.on('line', (line) => {
  try {
    const c = JSON.parse(line);
    if (c.type === 'get_state') {
      console.log(JSON.stringify({id:c.id,type:'response',command:'get_state',success:true,data:{sessionId:'pi-ml-1'}}));
    } else if (c.type === 'prompt') {
      fs.appendFileSync(process.argv[2], JSON.stringify(c.message) + '\n');
      console.log(JSON.stringify({id:c.id,type:'response',command:'prompt',success:true}));
      console.log(JSON.stringify({type:'agent_start'}));
      console.log(JSON.stringify({type:'message_update',assistantMessageEvent:{type:'text_delta',delta:'multiline-ack'}}));
      console.log(JSON.stringify({type:'agent_end'}));
    } else if (c.type) {
      console.log(JSON.stringify({id:c.id,type:'response',command:c.type,success:true,data:{}}));
    }
  } catch {}
});
rl.on('close', () => process.exit(0));
`), 0o644)
	_ = os.WriteFile(cmdPath, []byte("@echo off\r\n\""+nodeExe+"\" \""+jsPath+"\" \""+promptLog+"\"\r\n"), 0o644)

	piPre := mustPreset(t, "pi")
	w.daemonMgrFor().envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\tester`,
		Agents: []agentcli.DetectedAgent{
			{Preset: piPre, Installed: true, Path: cmdPath, Version: "1.0.0"},
		},
	}

	projDir := t.TempDir()
	w.OpenNewSession("local", projDir)
	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatal("expected *NewSessionPane")
	}
	ns.AgentID = "pi"
	ns.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	tt.Type("first line")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("second line")
	tt.Key(0, ui.KeyEnter)

	waitFor(t, tt, func() bool {
		if at := w.ActiveTab(); at != nil && at.Focused != nil {
			_, isAP := at.Focused.Leaf.(*AgentSessionPane)
			return isAP
		}
		return false
	}, "NewSessionPane launched AgentSessionPane for Pi")

	ap := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
	defer ap.Close()
	waitFor(t, tt, func() bool {
		return ap.Sess != nil && ap.Sess.Snapshot().State == agentproto.StateDone && tt.HasText("multiline-ack")
	}, "Pi multiline initial prompt reply")

	b, rerr := os.ReadFile(promptLog)
	if rerr != nil {
		t.Fatalf("read prompt log: %v", rerr)
	}
	var sent string
	_ = json.Unmarshal([]byte(strings.TrimSpace(string(b))), &sent)
	if sent != "first line\nsecond line" {
		t.Fatalf("Pi initial multiline prompt = %q, want %q", sent, "first line\nsecond line")
	}
}

func TestChallengerR2GitDrawerRestoreReposLocateExplorerInspector(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.GitFollowPinned = true
		v.ExplorerFollowPinned = false
	})

	repoA := t.TempDir()
	initTempGitRepo(t, repoA)
	runGit(t, repoA, "checkout", "-b", "feat-a")
	subA := filepath.Join(repoA, "sub")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(subA, "a.go")
	if err := os.WriteFile(fileA, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	repoB := t.TempDir()
	initTempGitRepo(t, repoB)
	runGit(t, repoB, "checkout", "-b", "feat-b")

	plainDir := filepath.Join(t.TempDir(), "not-a-repo")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Apply restored WinState with a tab in repoA + GitFollowPinned=true.
	t.Run("RestoredTabWithPinnedGit", func(t *testing.T) {
		w := realWS(t)
		defer w.CloseSources()
		w.Apply(&WinState{
			RightOpen: true,
			RightPage: rightGit,
			Tabs: []TabState{
				{
					Rename: "restored",
					Root: &NodeState{
						Cwd:      repoA,
						TargetID: "local",
					},
				},
			},
		})
		if len(w.Tabs) == 0 || w.ActiveTab() == nil || w.ActiveTab().Focused == nil {
			t.Fatal("expected restored tab")
		}
		if _, ok := w.ActiveTab().Focused.Leaf.(*termview.Pane); !ok {
			t.Fatalf("expected restored *termview.Pane, got %T", w.ActiveTab().Focused.Leaf)
		}

		tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
		tt.Frame()
		tt.Advance(300 * time.Millisecond)

		g := w.gitPanelFor()
		waitFor(t, tt, func() bool { return g.st != nil && !g.notRepo }, "restored tab git bind")
		if g.st.Branch != "feat-a" {
			t.Errorf("BUG R2-B: restored tab (Cwd=%q) with GitFollowPinned=true bound Git drawer to %q (branch %q) instead of feat-a", repoA, g.root, g.st.Branch)
		}
	})

	w := NewBare(nil)
	defer w.CloseSources()
	w.GitOpen()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)

	g := w.gitPanelFor()
	// 2. Switching to SwarmPane / editorpane.Pane / AgentSessionPane updates gitTarget() cleanly.
	mgr := w.ensureSwarmMgr()
	sn := mgr.CreateSwarm("sw", repoB, "local", false)
	sp := NewSwarmPane(w)
	sp.activeID = sn.ID
	w.pushTabIn(sp, "Swarm", w.curSpaceKey())
	if tgt := w.gitTarget(); tgt == nil || !strings.EqualFold(filepath.Clean(tgt.dir), filepath.Clean(repoB)) {
		t.Fatalf("SwarmPane gitTarget = %+v, want %q", tgt, repoB)
	}

	ep := editorpane.New(theme.Dark)
	if err := ep.OpenFile(fileA, 1, 1); err != nil {
		t.Fatal(err)
	}
	w.pushTabIn(ep, "Editor", w.curSpaceKey())
	if tgt := w.gitTarget(); tgt == nil || !strings.EqualFold(filepath.Clean(tgt.dir), filepath.Clean(subA)) {
		t.Fatalf("editorpane gitTarget = %+v, want %q", tgt, subA)
	}

	// 3. pickChoose(plainDir) -> git init -> Locate left-click vs Locate right-click.
	sessB := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: repoB, State: agentproto.StateIdle,
	})
	apB := NewAgentSessionPane(w, sessB, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: repoB})
	w.pushTabIn(apB, "Pi-B", w.curSpaceKey())
	tt.Frame()

	g.pickFS = vfs.Local
	g.pickChoose(plainDir)
	waitFor(t, tt, func() bool { return g.notRepo && !g.resolving }, "pickChoose non-repo")
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.git.init")); err != nil {
		t.Fatalf("click git init after pickChoose: %v", err)
	}
	waitFor(t, tt, func() bool { return g.st != nil && !g.notRepo }, "git init resolved")
	tt.Frame()

	// Locate button sits immediately left of More (22px) with 4px gap at the right edge of the git header.
	gitHdrRect, ok := tt.Find(i18n.T("gotta.git.title"))
	if !ok {
		t.Fatalf("missing git header title in %v", tt.Texts())
	}
	locX := float32(1280) - 8 - 22 - 4 - 12
	locY := gitHdrRect.Y + gitHdrRect.H/2

	// Left-click Locate: one-shot follow to focused apB (repoB), keeping g.pinned = true!
	tt.ClickAt(locX, locY)
	waitFor(t, tt, func() bool {
		return g.st != nil && g.st.Branch == "feat-b"
	}, "Locate left-click one-shot follow to repoB "+g.debugState())
	if !g.pinned || g.manualPick {
		t.Fatalf("after Locate left-click: pinned=%v manualPick=%v, want pinned=true manualPick=false", g.pinned, g.manualPick)
	}

	// Switch focus to AgentSessionPane in repoA/sub: while still pinned, Git drawer stays on repoB.
	sessA := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: subA, State: agentproto.StateIdle,
	})
	apA := NewAgentSessionPane(w, sessA, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: subA})
	w.pushTabIn(apA, "Pi-A", w.curSpaceKey())
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	if g.st == nil || g.st.Branch != "feat-b" {
		t.Fatalf("pinned Git drawer should stay on feat-b, got %+v", g.st)
	}

	// Right-click Locate: toggles g.pinned to false, persists GitFollowPinned=false, and follows repoA!
	tt.RightClickAt(locX, locY)
	waitFor(t, tt, func() bool {
		return g.st != nil && g.st.Branch == "feat-a"
	}, "Locate right-click unpin + follow repoA "+g.debugState())
	if g.pinned {
		t.Fatal("expected g.pinned == false after Locate right-click")
	}
	if settings.Current().Values().GitFollowPinned {
		t.Fatal("expected GitFollowPinned == false persisted after Locate right-click")
	}

	// Switching between two valid repos (repoA <-> repoB) now auto-follows!
	w.Activate(indexOfTabWithLeaf(w, apB))
	tt.Frame()
	waitFor(t, tt, func() bool { return g.st != nil && g.st.Branch == "feat-b" }, "auto-follow switch to repoB")

	// 4. Explorer (auto mode) + Inspector (Info tab) consistency when focusing AgentSessionPane in repoA/sub.
	// Switch to Inspector Info tab BEFORE switching back to apA (so Git view is NOT rendered!).
	w.OpenInfoDrawer()
	w.Activate(indexOfTabWithLeaf(w, apA))
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	// Check Explorer auto mode:
	e := w.explorerFor()
	if !e.auto {
		t.Fatal("expected Explorer auto == true")
	}
	if !strings.EqualFold(filepath.Clean(e.root), filepath.Clean(repoA)) {
		t.Errorf("Explorer auto root = %q, want git root %q", e.root, repoA)
	}

	// Check Inspector Info tab: should show apA's CWD (subA) and NOT stale feat-b branch from repoB!
	if !tt.HasText(subA) {
		t.Errorf("Inspector Info tab missing focused AgentSessionPane CWD %q: %v", subA, tt.Texts())
	}
	if tt.HasText("feat-b") {
		t.Errorf("BUG R2-A: Inspector Info tab shows stale branch 'feat-b' from repoB while focused AgentSessionPane is in repoA (feat-a): %v", tt.Texts())
	}
}

func indexOfTabWithLeaf(w *Workspace, leaf PaneContent) int {
	for i, tb := range w.Tabs {
		if tb != nil && tb.Focused != nil && tb.Focused.Leaf == leaf {
			return i
		}
	}
	return -1
}
