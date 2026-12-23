package workspace

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentrules"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
)

// The list is the half of the navigator a person watches instead of
// cycling panes, so its order is its message: whoever needs a person sits
// at the top, saying what it is waiting for.
func TestTheAgentListPutsTheOneNeedingAPersonFirst(t *testing.T) {
	testStore(t)
	w := newWS(t)
	t1 := w.pushTabIn(&fakePane{title: "p1", cwd: "~"}, "p1", spaceKey("", localSpaceID))
	t2 := w.pushTabIn(&fakePane{title: "p2", cwd: "~"}, "p2", spaceKey("", localSpaceID))
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		t1.Leaves()[0]: {State: "working", App: "claude", Msg: "editing"},
		t2.Leaves()[0]: {State: "blocked", App: "codex", Msg: "approve?"},
	}

	rows := w.navAgentEntries()
	if len(rows) != 2 {
		t.Fatalf("the list holds %d agents, want the two that report: %+v", len(rows), rows)
	}
	if rows[0].name != "codex" || rows[0].state != "blocked" {
		t.Fatalf("the top row is %s/%s, want the blocked codex", rows[0].name, rows[0].state)
	}
	if rows[0].msg != "approve?" {
		t.Fatalf("the blocked agent's message = %q, want what it is waiting on", rows[0].msg)
	}
	if rows[1].name != "claude" || rows[1].state != "working" {
		t.Fatalf("the second row is %s/%s, want the working claude", rows[1].name, rows[1].state)
	}
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{"codex", "claude", "approve?"} {
		if !tt.HasText(want) {
			t.Fatalf("the sidebar is missing %q: %v", want, tt.Texts())
		}
	}
}

// An agent in a plain local pane reports nothing to anybody: the screen is
// the only thing that can say it is there, and the list has to believe it.
func TestAnAgentOnAScreenJoinsTheListWithoutAReport(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tab := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	leaves := tab.Leaves()
	if len(leaves) != 1 {
		t.Fatalf("the tab holds %d panes, want one", len(leaves))
	}
	w.paneRule = map[*PaneNode]agentrules.Hit{
		leaves[0]: {Agent: "pi", State: "blocked", RuleID: "waiting_for_input"},
	}

	rows := w.navAgentEntries()
	var found *navAgentEntry
	for i := range rows {
		if rows[i].name == "pi" {
			found = &rows[i]
		}
	}
	if found == nil {
		t.Fatalf("the pi on the pane's screen never reached the list: %+v", rows)
	}
	if !found.screen || found.tab != tab || found.node != leaves[0] {
		t.Fatalf("the screen row is %+v, want one pointing at the pane", *found)
	}
	if found.state != "blocked" {
		t.Fatalf("a live probed agent reads %q, want blocked", found.state)
	}
	tt := frameOutline(w)
	tt.Frame()
	// The project tree row shows the tab title ("ps") with the agent icon,
	// while the Agents list at the bottom names the agent ("pi") and state.
	if got := countText(tt.Texts(), "pi"); got < 1 {
		t.Fatalf("the agents list should name the agent 'pi', found %d: %v",
			got, tt.Texts())
	}
	if got := countText(tt.Texts(), "ps"); got < 2 {
		t.Fatalf("both the tree row and the agents list should show tab 'ps', found %d: %v",
			got, tt.Texts())
	}
}

// Inside one state, being told beats being read: a self-reported status
// outranks a screen guess in the same urgency bucket.
func TestAReportedStateOutranksAnInferredOne(t *testing.T) {
	told := navAgentEntry{name: "codex", state: "working"}
	guessed := navAgentEntry{name: "codex", state: "working", screen: true}
	if !navAgentLess(told, guessed) || navAgentLess(guessed, told) {
		t.Fatal("a reported state and an inferred one are not ordered against each other")
	}
	blocked := navAgentEntry{name: "zzz", state: "blocked"}
	if !navAgentLess(blocked, told) {
		t.Fatal("the state that needs a person must outrank a working one")
	}
	done := navAgentEntry{name: "aaa", state: "done"}
	if !navAgentLess(told, done) {
		t.Fatal("an agent that finished its sentence must sit below one still working")
	}
}

// Folding the list keeps its head: the fold has to be undoable from where
// it was folded, and the tree takes the panel the list gave up.
func TestAFoldedAgentListKeepsItsHead(t *testing.T) {
	testStore(t)
	w := newWS(t)
	t1 := w.pushTabIn(&fakePane{title: "p1", cwd: "~"}, "p1", spaceKey("", localSpaceID))
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		t1.Leaves()[0]: {State: "blocked", App: "codex", Msg: "approve?"},
	}
	w.setFold(outlineSectAgents, false) // folded by choice
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.outline.agents")) {
		t.Fatalf("a folded list lost its head, so it cannot be unfolded: %v", tt.Texts())
	}
	if countText(tt.Texts(), "approve?") > 1 {
		t.Fatalf("a folded list still shows its agents: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.sidebar.projects")) {
		t.Fatalf("folding the list took the tree with it: %v", tt.Texts())
	}
}

// One name, two agents: a pi in a local pane and a pi in an SSH pane carry
// distinct host tags so they do not read as duplicates.
func TestTwoAgentsWithOneNameSayWhoseMachineTheyAreOn(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sshTab := w.pushTabIn(&termview.Pane{Sess: &session.Session{SSHHost: "box-01"}}, "ssh", spaceKey("", localSpaceID))
	locTab := w.pushTabIn(&termview.Pane{Sess: &session.Session{}}, "local", spaceKey("", localSpaceID))
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		sshTab.Leaves()[0]: {State: "working", App: "pi"},
	}
	w.paneRule = map[*PaneNode]agentrules.Hit{
		locTab.Leaves()[0]: {Agent: "pi"},
	}

	var got []navAgentEntry
	for _, r := range w.navAgentEntries() {
		if r.name == "pi" {
			got = append(got, r)
		}
	}
	if len(got) != 2 {
		t.Fatalf("the list holds %d pi rows, want both: %+v", len(got), got)
	}
	if got[0].where == got[1].where {
		t.Fatalf("both rows claim %s — that is one agent listed twice: %+v", got[0].where, got)
	}
	w.Activate(0)
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("box-01") {
		t.Fatalf("the sidebar never prints the ssh machine: %v", tt.Texts())
	}
}

// A screen row's machine is the pane's own: the host it was ssh'd to, and
// this machine when it was not. A pane with no session of ours makes no
// claim at all rather than guessing local.
func TestAScreenRowNamesTheHostItsPaneIsOn(t *testing.T) {
	if got, want := navAgentWhere(&PaneNode{Leaf: &termview.Pane{
		Sess: &session.Session{SSHHost: "dgx-head"}}}), "dgx-head"; got != want {
		t.Fatalf("an ssh pane reads %q, want the host %q", got, want)
	}
	if got, want := navAgentWhere(&PaneNode{Leaf: &termview.Pane{
		Sess: &session.Session{}}}), localSourceName(); got != want {
		t.Fatalf("a local pane reads %q, want this machine %q", got, want)
	}
	if got := navAgentWhere(&PaneNode{Leaf: &fakePane{title: "pwsh"}}); got != "" {
		t.Fatalf("a pane with no session of ours claims %q, want no claim", got)
	}
}

// Multi-turn sessions in Codex set Terminal.Title once from the first prompt
// ("Ping | wangs") and leave it fixed across later turns. extractAgentTask
// must surface live working steps/spinners, blocker questions, and the latest
// submitted prompt rather than sticking on turn 1.
func TestExtractAgentTaskTracksCurrentWorkAcrossTurns(t *testing.T) {
	workingSpecific := `› 查找下一个日本人写的育儿百科的epub版本并下载
  取渠道。

• Browsing the web (3s • esc to interrupt)
› Ask Codex to do anything`
	if got := extractAgentTask(workingSpecific, workingSpecific, "codex", "working"); got != "Browsing the web" {
		t.Fatalf("working specific spinner = %q, want Browsing the web", got)
	}

	workingWithStep := `› 查找下一个日本人写的育儿百科的epub版本并下载
  取渠道。

• Searched the web for 松田道雄 育児の百科

• Working (8s • esc to interrupt)`
	if got := extractAgentTask(workingWithStep, workingWithStep, "codex", "working"); got != "Searched the web for 松田道雄 育児の百科" {
		t.Fatalf("working generic spinner + step = %q, want latest step", got)
	}

	workingPromptOnly := `› 查找下一个日本人写的育儿百科的epub版本并下载
  取渠道。

• Working (1s • esc to interrupt)`
	if got := extractAgentTask(workingPromptOnly, workingPromptOnly, "codex", "working"); got != "查找下一个日本人写的育儿百科的epub版本并下载取渠道。" {
		t.Fatalf("working prompt fallback = %q, want current prompt", got)
	}

	workingProse := `› 查找下一个日本人写的育儿百科的epub版本并下载
  取渠道。

• Searched the web for 松田道雄

• 你说的应该是日本儿科医生松田道雄写的《育児の百科》，
  中文译本名为《育儿百科》。

• Working (14s • esc to interrupt)`
	if got := extractAgentTask(workingProse, workingProse, "codex", "working"); got != "查找下一个日本人写的育儿百科的epub版本并下载取渠道。" {
		t.Fatalf("working while streaming prose = %q, want current prompt", got)
	}

	idleTurn2 := `› ping

• pong

› 查找下一个日本人写的育儿百科的epub版本并下载
  取渠道。

• Browsing the web

  Worked for 19s • 11:54

› Ask Codex to do anything

  GPT-6-Luna default · ~ · Ping
  ← for agents · ? for shortcuts`
	if got := extractAgentTask(idleTurn2, idleTurn2, "codex", "idle"); got != "查找下一个日本人写的育儿百科的epub版本并下载取渠道。" {
		t.Fatalf("idle turn 2 prompt = %q, want joined turn 2 prompt", got)
	}

	unsubmittedDraft := idleTurn2[:strings.Index(idleTurn2, "› Ask Codex")] + "› unsubmitted draft\n\n  GPT-6-Luna default · ~ · Ping"
	if got := extractAgentTask(unsubmittedDraft, unsubmittedDraft, "codex", "idle"); got != "查找下一个日本人写的育儿百科的epub版本并下载取渠道。" {
		t.Fatalf("unsubmitted draft leaked: %q", got)
	}

	blockedPrompt := `› fix build

• Allow Codex to run go test ./... ?

› 1. Yes
  2. No
Press enter to confirm or esc to cancel`
	if got := extractAgentTask(blockedPrompt, blockedPrompt, "codex", "blocked"); got != "Allow Codex to run go test ./... ?" {
		t.Fatalf("blocked prompt = %q, want blocker question", got)
	}
}

func countText(texts []string, want string) int {
	n := 0
	for _, s := range texts {
		if strings.TrimSpace(s) == want {
			n++
		}
	}
	return n
}

// A full-screen agent sitting at a menu is the state worth showing, and a
// static screen repaints nothing: the poll has to keep its own clock, or the
// badge freezes at whatever it learned while the screen still moved — and an
// agent that started while nobody was looking never showed up at all.
func TestThePollKeepsItsOwnClock(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.muxFollow()
	at := w.muxNext
	if !at.After(time.Now()) {
		t.Fatal("nothing armed: the poll would wait for somebody to repaint the window")
	}
	w.muxFollow() // the paint path calls it as well
	if w.muxNext != at {
		t.Fatal("a second timer was armed; the paint path and the timer would multiply")
	}
	w.muxNext = time.Now().Add(-time.Second)
	w.muxFollow()
	if !w.muxNext.After(time.Now()) {
		t.Fatal("the chain stopped: the badge would go stale again")
	}
}

func TestWindowsKnownAgentCmdlineAndSnapshotDetection(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows process-tree detection test")
	}
	if got := directAgentExe("C:\\tools\\codex.EXE"); got != "codex" {
		t.Fatalf("directAgentExe(codex) = %q", got)
	}
	if got := directAgentExe("node.exe"); got != "" {
		t.Fatalf("directAgentExe(node.exe) = %q, want empty", got)
	}
	if got := agentFromCmdline(`"C:\Program Files\nodejs\node.exe" C:\Users\u\AppData\Roaming\npm\node_modules\@openai\codex\bin\codex.js`); got != "codex" {
		t.Fatalf("agentFromCmdline(codex) = %q", got)
	}
	if got := agentFromCmdline(`"C:\Program Files\nodejs\node.exe" server.js --port 3000`); got != "" {
		t.Fatalf("agentFromCmdline(plain node server) = %q, want empty", got)
	}
	if cmd := procCommandLine(os.Getpid()); cmd == "" {
		t.Fatal("procCommandLine(self) returned empty")
	}
	parent, names := snapshotProcs()
	parent[999999] = 888888
	names[999999] = "claude.exe"
	parent[888888] = 777777
	names[888888] = "pwsh.exe"
	if got := agentUnderTree(777777, parent, names); got != "claude" {
		t.Fatalf("agentUnderTree = %q, want claude", got)
	}
}

func TestNavWhereUsesInlineSSHHost(t *testing.T) {
	testStore(t)
	inlineNamed := &session.Session{}
	inlineNamed.SetInlineSSH(&session.InlineSSH{Host: "gpu-02", Args: []string{"-p", "2222"}})
	if got := navAgentWhere(&PaneNode{Leaf: &termview.Pane{Sess: inlineNamed}}); got != "gpu-02" {
		t.Fatalf("inline ssh with host = %q, want gpu-02", got)
	}
	if host, args, ok := muxSSH(inlineNamed); !ok || host != "gpu-02" || len(args) != 2 {
		t.Fatalf("muxSSH(inlineNamed) = (%q, %v, %v), want gpu-02", host, args, ok)
	}

	inlineAnon := &session.Session{}
	inlineAnon.SetInlineSSH(&session.InlineSSH{})
	if got := navAgentWhere(&PaneNode{Leaf: &termview.Pane{Sess: inlineAnon}}); got != "ssh" {
		t.Fatalf("inline ssh without host = %q, want ssh (never local)", got)
	}
}
