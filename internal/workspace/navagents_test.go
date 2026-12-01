package workspace

import (
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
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
	aReportingMachine(t, w) // t2 blocked codex "approve?", t3 working claude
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
	// A plain shell with a foreground name (t1) and a finished terminal
	// (t9) are not agents and have no business in the list.
	for _, r := range rows {
		if r.name == "api-host" {
			t.Fatalf("a shell with nothing to report joined the list: %+v", rows)
		}
	}
	// And the tree says them too, with the message on its own line.
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{"codex", "claude", "approve?"} {
		if !tt.HasText(want) {
			t.Fatalf("the sidebar is missing %q: %v", want, tt.Texts())
		}
	}
}

// An agent in a plain local pane reports nothing to anybody: no core, no
// status line. The screen is the only thing that can say it is there, and
// the list has to believe it — this is the pane a person is most likely to
// be watching, and it has no other way to be seen.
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
	// The screen said what it said: a rule's state is the row's state,
	// unchanged, so a person reading the colour reads the rule.
	if found.state != "blocked" {
		t.Fatalf("a live probed agent reads %q, want working", found.state)
	}
	tt := frameOutline(w)
	tt.Frame()
	if got := countText(tt.Texts(), "pi"); got < 2 {
		t.Fatalf("the tree row and the list should each say the agent once, found %d: %v",
			got, tt.Texts())
	}
}

// The same agent must not be two rows with two truths: a client tab's
// terminal speaks for itself, and the pane under it is that terminal.
func TestAReportedTerminalIsNotListedTwice(t *testing.T) {
	testStore(t)
	terms := boxTerms()
	w, hu, tb := newHCMachineFixture(t, "box-01", terms)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: terms})
	w.srcs.add(src)
	// The client tab's pane streams the blocked codex's terminal. The
	// core already spoke for that agent, so the pane under it must not
	// become a second row with a second truth.
	leaf := &PaneNode{Leaf: &fakePane{title: "t2", hc: "box-01/t2"}}
	tb.Root, tb.Focused = leaf, leaf
	hu.ids[leaf.Leaf] = "box-01/t2"
	if w.navTermFor(tb, leaf) == nil {
		t.Fatal("the pane is not wired to its terminal, so the check would prove nothing")
	}
	names := map[string]int{}
	for _, r := range w.navAgentEntries() {
		names[r.name]++
	}
	for name, n := range names {
		if n > 1 {
			t.Fatalf("%s is listed %d times, want once", name, n)
		}
	}
	if names["codex"] != 1 || names["claude"] != 1 {
		t.Fatalf("the reported agents are not both listed once: %v", names)
	}
}

// Inside one state, being told beats being read: a core that says
// "working" and a screen we matched ourselves are not equally trustworthy,
// and the one a person can act on should be the one they read first.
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
	aReportingMachine(t, w)
	w.setFold(outlineSectAgents, false) // folded by choice
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.outline.agents")) {
		t.Fatalf("a folded list lost its head, so it cannot be unfolded: %v", tt.Texts())
	}
	if tt.HasText("approve?") {
		t.Fatal("a folded list still shows its agents")
	}
	if !tt.HasText(i18n.T("gotta.nav.local")) {
		t.Fatalf("folding the list took the tree with it: %v", tt.Texts())
	}
}

// One name, two agents: a pi in the window's own pane and a pi a core
// reported from another box. In a list of bare names that is
// indistinguishable from one agent printed twice, so every row carries the
// machine it lives on.
func TestTwoAgentsWithOneNameSayWhoseMachineTheyAreOn(t *testing.T) {
	testStore(t)
	w := newWS(t)
	told := hc.Terminal{Address: "box-01/p1", State: "live", CreatedMS: 7,
		Status: &hc.Status{State: "working", App: "pi"}, Reported: true}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{told}})
	w.srcs.add(src)
	tab := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	leaf := tab.Leaves()[0]
	w.paneRule = map[*PaneNode]agentrules.Hit{leaf: {Agent: "pi"}}

	var got []navAgentEntry
	for _, r := range w.navAgentEntries() {
		if r.name == "pi" {
			got = append(got, r)
		}
	}
	if len(got) != 2 {
		t.Fatalf("the list holds %d pi rows, want the core's and the screen's: %+v", len(got), got)
	}
	if got[0].screen == got[1].screen {
		t.Fatalf("both rows came from the same source, so one agent is listed twice: %+v", got)
	}
	for _, r := range got {
		if !r.screen && r.where == "" {
			t.Fatalf("a core's row that names no machine reads as a duplicate: %+v", r)
		}
	}
	if got[0].where == got[1].where {
		t.Fatalf("both rows claim %s — that is one agent listed twice: %+v", got[0].where, got)
	}
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("box-01") {
		t.Fatalf("the sidebar never prints the core's machine: %v", tt.Texts())
	}
}

// A pane restored from the save file streams its core terminal — it was
// built by the same bridge a live open uses — but it never passed through
// the client's binder, so the only pairing left is the one on the pane.
// Ignore that and the pane reads as a plain shell: the core's word for
// what the agent is doing disappears from its row, and the agent turns up
// in the list twice, once told and once read off its own screen.
func TestARestoredClientPaneKeepsWhatItsCoreSays(t *testing.T) {
	testStore(t)
	w := newWS(t)
	reported := hc.Terminal{Address: "t2sw", State: "live", CreatedMS: 7,
		Status: &hc.Status{State: "blocked", App: "pi", Msg: "approve?"}, Reported: true,
		// The shape the core really sends: the terminal's foreground is its
		// integrated shell the whole time the agent runs inside it, so a
		// foreground that is a shell must not veto the reported agent.
		Foreground: &hc.Foreground{Name: "pwsh.exe", PID: 11696}}
	src := newHerdrSource(hc.Options{Machine: ""}, nil, &fakeHC{terms: []hc.Terminal{reported}})
	w.srcs.add(src)
	// The restored pane: no client bookkeeping, only the terminal it carries.
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}, HCTerminal: "t2sw"}, Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	// The rules would have named this agent too, with nothing to say.
	w.paneRule = map[*PaneNode]agentrules.Hit{leaf: {Agent: "pi"}}

	if w.navTermFor(tab, leaf) == nil {
		t.Fatal("the pane's own terminal was not believed, so it reads as a plain shell")
	}
	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "pi" || a.state != "blocked" || a.msg != "approve?" {
		t.Fatalf("the pane row lost what the core said about it: %+v", a)
	}
	var n int
	for _, r := range w.navAgentEntries() {
		if r.name == "pi" {
			n++
			if r.screen {
				t.Fatalf("the list read the agent off the screen when its core had told us: %+v", r)
			}
			if r.state != "blocked" || r.msg != "approve?" {
				t.Fatalf("the row dropped the core's word: %+v", r)
			}
		}
	}
	if n != 1 {
		t.Fatalf("one agent in one pane is listed %d times, want once", n)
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

// "working" alone is half an answer. The core carries the agent's own line
// about the task — its title when it sent no note, and a percentage when it
// reported one — and a list that drops both says busy where it could have
// said what, and how far along.
func TestARowSaysWhatTheAgentIsDoing(t *testing.T) {
	testStore(t)
	w := newWS(t)
	prog := 40
	terms := []hc.Terminal{
		{Address: "box-01/w1", State: "live", CreatedMS: 1, Reported: true,
			Status: &hc.Status{State: "working", App: "codex", Title: "read the failing test"}},
		{Address: "box-01/w2", State: "live", CreatedMS: 2, Reported: true,
			Status: &hc.Status{State: "working", App: "claude", Progress: &prog}},
	}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: terms})
	w.srcs.add(src)
	rows := w.navAgentEntries()
	if len(rows) != 2 {
		t.Fatalf("the list holds %d rows, want both agents: %+v", len(rows), rows)
	}
	if rows[0].name != "claude" || rows[0].msg != "40%" {
		t.Fatalf("the agent that reported a percentage reads %q/%q, want the number", rows[0].name, rows[0].msg)
	}
	if rows[1].name != "codex" || rows[1].msg != "read the failing test" {
		t.Fatalf("the agent that named its task reads %q/%q, want the task", rows[1].name, rows[1].msg)
	}
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{"read the failing test", "40%"} {
		if !tt.HasText(want) {
			t.Fatalf("the sidebar never prints %q: %v", want, tt.Texts())
		}
	}
}

// Codex and Pi write the task in the terminal's own title (Terminal.Title)
// while keeping Status.Msg and Status.Title empty. Both the tree pane row
// and the agent list must fall back to that title (and Status.Kind when
// blocked), while ignoring bare program/shell executable titles.
func TestAHCAgentCarriesItsTerminalTitleAndKind(t *testing.T) {
	testStore(t)
	w := newWS(t)
	perm := "permission"
	terms := []hc.Terminal{
		{Address: "t1", State: "live", CreatedMS: 1, Reported: true,
			Title:      "Ping | wangs",
			Foreground: &hc.Foreground{Name: "pwsh.exe"},
			Status:     &hc.Status{State: "done", App: "codex"}},
		{Address: "t2", State: "live", CreatedMS: 2, Reported: true,
			Title:      `C:\Program Files\WindowsApps\pwsh.exe`,
			Foreground: &hc.Foreground{Name: "pwsh.exe"},
			Status:     &hc.Status{State: "blocked", App: "claude", Kind: &perm}},
		{Address: "t3", State: "live", CreatedMS: 3, Reported: true,
			Title:  "codex",
			Status: &hc.Status{State: "working", App: "codex"}},
	}
	src := newHerdrSource(hc.Options{Machine: ""}, nil, &fakeHC{terms: terms})
	w.srcs.add(src)
	leaf := &PaneNode{Leaf: &fakePane{title: "t1", hc: "t1"}, Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf, bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey(src.Key(), "_")}
	w.Tabs = append(w.Tabs, tab)
	w.useSpace(tab.Space)

	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "codex" || a.state != "done" || a.msg != "Ping | wangs" {
		t.Fatalf("tree agent = %+v, want codex/done with Terminal.Title", a)
	}
	rows := w.navAgentEntries()
	got := map[string]string{}
	for _, r := range rows {
		got[r.term.Address] = r.msg
	}
	if got["t1"] != "Ping | wangs" {
		t.Fatalf("t1 detail = %q, want Terminal.Title", got["t1"])
	}
	if got["t2"] != "permission" {
		t.Fatalf("t2 detail = %q, want Status.Kind without shell exe title", got["t2"])
	}
	if got["t3"] != "" {
		t.Fatalf("t3 detail = %q, want empty when title equals agent name", got["t3"])
	}
	tt := frameOutline(w)
	tt.Frame()
	if n := countText(tt.Texts(), "Ping | wangs"); n != 2 {
		t.Fatalf("expected Ping | wangs in both tree and agent list, got %d: %v", n, tt.Texts())
	}
	if !tt.HasText("permission") {
		t.Fatalf("blocked kind missing from sidebar: %v", tt.Texts())
	}
}

type screenHC struct {
	mu      sync.Mutex
	terms   []hc.Terminal
	screens map[string]string
}

func (s *screenHC) Terminals() []hc.Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]hc.Terminal(nil), s.terms...)
}

func (s *screenHC) Get(addr string) *hc.Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.terms {
		if s.terms[i].Address == addr {
			cp := s.terms[i]
			return &cp
		}
	}
	return nil
}

func (s *screenHC) ReadScreen(addr string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screens[addr]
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

func TestAHCAgentPrefersCurrentWorkOverFirstTurnTitle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sub := &screenHC{
		terms: []hc.Terminal{
			{
				Address:   "t1",
				State:     "live",
				CreatedMS: 1,
				Reported:  true,
				Title:     "Ping | wangs",
				Status:    &hc.Status{State: "working", App: "codex"},
			},
		},
		screens: map[string]string{
			"t1": "› 查找育儿百科\n\n• Browsing the web (3s • esc to interrupt)\n",
		},
	}
	src := newHerdrSource(hc.Options{Machine: ""}, nil, sub)
	w.srcs.add(src)
	leaf := &PaneNode{Leaf: &fakePane{title: "t1", hc: "t1"}, Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf, bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey(src.Key(), "_")}
	w.Tabs = append(w.Tabs, tab)
	w.useSpace(tab.Space)

	pollOnce := func() {
		w.muxPollAt = time.Time{}
		w.maybeMuxPoll()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			w.drainWork()
			if !w.muxBusy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		w.drainWork()
	}

	pollOnce()
	if a := w.navAgentFor(tab, leaf); a == nil || a.msg != "Browsing the web" {
		t.Fatalf("working tree agent = %+v, want Browsing the web", a)
	}
	rows := w.navAgentEntries()
	if len(rows) != 1 || rows[0].msg != "Browsing the web" {
		t.Fatalf("working agent list = %+v, want Browsing the web", rows)
	}

	sub.mu.Lock()
	sub.terms[0].Status = &hc.Status{State: "idle", App: "codex"}
	sub.screens["t1"] = "› 查找育儿百科\n\n• 已整理结果\n\n  Worked for 19s • 11:54\n\n› Ask Codex to do anything\n  GPT-6-Luna default · ~ · Ping\n"
	sub.mu.Unlock()

	pollOnce()
	tt := frameOutline(w)
	tt.Frame()
	if n := countText(tt.Texts(), "查找育儿百科"); n != 2 {
		t.Fatalf("expected current turn prompt in both tree and list, got %d: %v", n, tt.Texts())
	}
	if tt.HasText("Ping | wangs") {
		t.Fatalf("stale turn-1 title leaked when current prompt was available: %v", tt.Texts())
	}
}

// Ctrl+C leaves a terminal reported but with its status cleared: the core
// keeps reported=true and sends status:null. Reading a field off that null
// used to be a nil dereference — which in this app is not a dropped frame
// but the whole window gone, and gone again on every launch while the
// terminal lives, because the sidebar paints before anything else does.
// With nothing to say, the terminal is not a row either: the tree and the
// list read one rule, and a name over no state is not something to watch.
func TestATerminalReportedWithNoStatusSurvivesThePaint(t *testing.T) {
	testStore(t)
	w := newWS(t)
	cleared := hc.Terminal{Address: "box-01/c1", State: "live", CreatedMS: 1,
		Reported: true, Foreground: &hc.Foreground{Name: "pi"}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{cleared}})
	w.srcs.add(src)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}, HCTerminal: "box-01/c1"}, Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	if rows := w.navAgentEntries(); len(rows) != 0 {
		t.Fatalf("a terminal with nothing to report was listed: %+v", rows)
	}
	if a := w.navAgentFor(tab, leaf); a != nil {
		t.Fatalf("a cleared status still read as an agent: %+v", a)
	}
	tt := frameOutline(w)
	tt.Frame() // the paint that used to take the window down
	if !tt.HasText(i18n.T("gotta.outline.no_agents")) {
		t.Fatalf("with no agent to show the list lost its own head: %v", tt.Texts())
	}
}

// A status that says "working" without naming a program, over a shell in
// the foreground, is a command running in a shell — `ping`, not an agent.
// The foreground gets the last word only when nothing reported a name.
func TestACommandRunningInAShellIsNotAnAgent(t *testing.T) {
	testStore(t)
	w := newWS(t)
	busy := hc.Terminal{Address: "box-01/s1", State: "live", CreatedMS: 3,
		Status:     &hc.Status{State: "working"},
		Foreground: &hc.Foreground{Name: "pwsh.exe"}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{busy}})
	w.srcs.add(src)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}, HCTerminal: "box-01/s1"}, Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	if a := w.navAgentFor(tab, leaf); a != nil {
		t.Fatalf("a shell running a command was called an agent: %+v", a)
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

// boxTerms is hcTerms addressed the way a core addresses the machine it
// was dialed into: machine first. A terminal addressed bare belongs to no
// machine, and a machine's source has no business listing it.
func boxTerms() []hc.Terminal {
	terms := hcTerms()
	for i := range terms {
		terms[i].Address = "box-01/" + terms[i].Address
		if terms[i].Parent != nil {
			p := "box-01/" + *terms[i].Parent
			terms[i].Parent = &p
		}
	}
	return terms
}

// aReportingMachine is a herdr core whose terminals speak for themselves.
func aReportingMachine(t *testing.T, w *Workspace) *herdrSource {
	t.Helper()
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: boxTerms()})
	w.srcs.add(src)
	return src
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
	// Past the armed moment the next call queues the one after it: the
	// chain has to keep going on its own.
	w.muxNext = time.Now().Add(-time.Second)
	w.muxFollow()
	if !w.muxNext.After(time.Now()) {
		t.Fatal("the chain stopped: the badge would go stale again")
	}
}

func TestParseHerdrSnapshotDirectlyPreservesAgentMetadataAndTitle(t *testing.T) {
	snap := `{
		"result": {
			"workspaces": [{"id": "ws1", "name": "work", "focused": true}],
			"tabs": [{"id": "tab1", "workspace_id": "ws1", "title": "main", "focused": true}],
			"panes": [
				{
					"id": "p1",
					"tab_id": "tab1",
					"terminal_id": "t1",
					"cwd": "D:/work/warp-go",
					"terminal_title": "⠋ codex — Fix mux sync",
					"terminal_title_stripped": "Fix mux sync",
					"agent_status": "working",
					"focused": false
				},
				{
					"id": "p2",
					"tab_id": "tab1",
					"terminal_id": "t2",
					"cwd": "D:/work/warp-go",
					"terminal_title_stripped": "pwsh.exe",
					"focused": true
				}
			],
			"agents": [
				{
					"name": "codex-main",
					"agent": "codex",
					"display_agent": "codex",
					"agent_status": "blocked",
					"pane_id": "p1",
					"terminal_id": "t1",
					"focused": true
				}
			],
			"layouts": [
				{
					"panes": [
						{"pane_id": "p1", "rect": {"x": 0, "y": 0, "width": 80, "height": 24}}
					]
				}
			]
		}
	}`
	ch, rects := parseHerdrSnapshot(snap)
	if len(rects) != 1 || rects["p1"] != ([4]int{0, 0, 80, 24}) {
		t.Fatalf("rects = %+v, want p1=(0,0,80,24)", rects)
	}
	var ag *muxChild
	for i := range ch {
		if ch[i].Kind == "agent" {
			ag = &ch[i]
			break
		}
	}
	if ag == nil {
		t.Fatalf("expected agent child from snapshot, got %+v", ch)
	}
	if ag.Agent != "codex" || ag.ID != "codex-main" || ag.State != "blocked" ||
		ag.Msg != "Fix mux sync" || ag.TerminalID != "t1" || ag.TabID != "tab1" || ag.WsID != "ws1" {
		t.Fatalf("parsed herdr agent = %+v", *ag)
	}
}

func TestHerdrMuxAgentsPopulateTreeAndAgentListWithoutScreenGuess(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tab := w.pushTabIn(&fakePane{title: "herdr", cwd: "~"}, "", spaceKey("", localSpaceID))
	leaf := tab.Leaves()[0]

	// Even if paneRule holds a screen guess from outer chrome, herdr mux owns
	// the truth for its pane and expands every live agent into the agent list.
	w.paneRule = map[*PaneNode]agentrules.Hit{
		leaf: {Agent: "maki", State: "idle", RuleID: "guess"},
	}
	w.muxStates = map[*PaneNode]*muxState{
		leaf: {
			Kind: "herdr",
			Children: []muxChild{
				{Kind: "agent", ID: "claude-1", Agent: "claude", Label: "claude · repo", State: "working", Msg: "Editing tests"},
				{Kind: "agent", ID: "codex-1", Agent: "codex", Label: "codex · api", State: "blocked", Msg: "Allow command?", Focused: false},
			},
		},
	}

	got := w.navAgentFor(tab, leaf)
	if got == nil || got.name != "codex" || got.state != "blocked" || got.msg != "Allow command?" || !got.told {
		t.Fatalf("navAgentFor(herdr) = %+v, want blocked codex with msg", got)
	}

	rows := w.navAgentEntries()
	if len(rows) != 2 {
		t.Fatalf("navAgentEntries = %+v, want 2 herdr mux agents and no screen duplicate", rows)
	}
	if rows[0].name != "codex" || rows[0].state != "blocked" || rows[0].mux == nil || rows[0].muxChild == nil {
		t.Fatalf("first agent row = %+v", rows[0])
	}
	if rows[1].name != "claude" || rows[1].state != "working" || rows[1].msg != "Editing tests" {
		t.Fatalf("second agent row = %+v", rows[1])
	}

	// A herdr mux pane with no running agents must stay clean, never reviving
	// the stale screen guess from outer mux output.
	w.muxStates[leaf] = &muxState{
		Kind:     "herdr",
		Children: []muxChild{{Kind: "pane", ID: "p1", Label: "pwsh", Depth: 3}},
	}
	if got := w.navAgentFor(tab, leaf); got != nil {
		t.Fatalf("empty herdr mux leaked screen guess: %+v", got)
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

func TestAClearedSSHHerdrTerminalClearsAgentListInsteadOfFallingBackToLocal(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sub := &screenHC{
		terms: []hc.Terminal{{
			Address:   "t1",
			State:     "live",
			CreatedMS: 1,
			Reported:  true,
			Status:    &hc.Status{State: "working", App: "codex"},
		}},
		screens: map[string]string{"t1": "› fix bug\n• Working (3s • esc to interrupt)\n"},
	}
	src := newHerdrSource(hc.Options{Via: "prod-ssh"}, nil, sub)
	w.srcs.add(src)
	leaf := &PaneNode{
		Leaf:   &termview.Pane{Sess: &session.Session{}, HCTerminal: "t1"},
		Source: src.Key(),
	}
	tab := &Tab{Root: leaf, Focused: leaf, bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey(src.Key(), "_")}
	w.Tabs = append(w.Tabs, tab)
	w.useSpace(tab.Space)

	// Simulate what the attach stream left behind in local Terminal/rules while codex ran.
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		leaf: {State: "idle", App: "codex"},
	}
	w.paneRule = map[*PaneNode]agentrules.Hit{
		leaf: {Agent: "codex", State: "idle", RuleID: "test"},
	}

	rows := w.navAgentEntries()
	if len(rows) != 1 || rows[0].name != "codex" || rows[0].where != "prod-ssh" {
		t.Fatalf("active ssh herdr entries = %+v, want 1 codex row on prod-ssh", rows)
	}

	// Ctrl+C closes codex inside SSH herdr: the core keeps Reported=true and clears Status=nil.
	sub.mu.Lock()
	sub.terms[0].Status = nil
	sub.terms[0].Foreground = &hc.Foreground{Name: "bash"}
	sub.mu.Unlock()

	if rows := w.navAgentEntries(); len(rows) != 0 {
		t.Fatalf("cleared ssh herdr codex lingered in list (or fell back to local): %+v", rows)
	}
	if got := w.navAgentFor(tab, leaf); got != nil {
		t.Fatalf("cleared ssh herdr leaf returned stale agent: %+v", got)
	}

	// Poll sweep also purges stale screen rule and OSC 7501 caches for the cleared core pane.
	w.muxPollAt = time.Time{}
	w.maybeMuxPoll()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if !w.muxBusy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.drainWork()
	if _, ok := w.paneRule[leaf]; ok {
		t.Fatalf("stale paneRule survived cleared core poll")
	}
	if _, ok := w.paneTold[leaf]; ok {
		t.Fatalf("stale paneTold survived cleared core poll")
	}
}

func TestNavWhereUsesSSHSourceAndInlineSSHHost(t *testing.T) {
	testStore(t)
	w := newWS(t)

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

	src := newHerdrSource(hc.Options{Via: "prod-ssh"}, nil, nil)
	w.srcs.add(src)
	hcLeaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}, Source: src.Key()}
	if got := w.navPaneWhere(nil, hcLeaf); got != "prod-ssh" {
		t.Fatalf("navPaneWhere(ssh herdrSource) = %q, want prod-ssh", got)
	}
}

func TestHerdrMuxEmptyStateAgentsDoNotStayListed(t *testing.T) {
	testStore(t)
	w := newWS(t)
	inlineSSH := &session.Session{}
	inlineSSH.SetInlineSSH(&session.InlineSSH{Host: "ssh-box"})
	tab := w.pushTabIn(&termview.Pane{Sess: inlineSSH}, "", spaceKey("", localSpaceID))
	leaf := tab.Leaves()[0]
	w.muxStates = map[*PaneNode]*muxState{
		leaf: {
			Kind: "herdr",
			Children: []muxChild{
				{Kind: "agent", ID: "codex-1", Agent: "codex", State: ""},
				{Kind: "pane", ID: "p1", Label: "bash", Depth: 3},
			},
		},
	}
	if got := w.navAgentFor(tab, leaf); got != nil {
		t.Fatalf("state-less herdr mux agent stayed active in tree: %+v", got)
	}
	if rows := w.navAgentEntries(); len(rows) != 0 {
		t.Fatalf("state-less herdr mux agent stayed in agent list: %+v", rows)
	}
}

// Scrolling a long Agents list must keep the section header ("Agents" / "代理")
// pinned above the scroll container rather than scrolling it out of view.
func TestStickyAgentsHeaderRemainsPinnedOnScroll(t *testing.T) {
	testStore(t)
	w := newWS(t)
	var terms []hc.Terminal
	for i := 0; i < 12; i++ {
		terms = append(terms, hc.Terminal{
			Address:   "box-01/a" + string(rune('a'+i)),
			State:     "live",
			CreatedMS: int64(i + 1),
			Reported:  true,
			Status:    &hc.Status{State: "working", App: "codex", Title: "task-" + string(rune('a'+i))},
		})
	}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: terms})
	w.srcs.add(src)
	w.setFold(outlineSectAgents, true)

	w.OutlineOpen()
	if e := w.explorerFor(); e != nil {
		e.frac = 1
		e.seen = true
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 460)
	tt.Frame()

	headBefore, ok := tt.Find(i18n.T("gotta.outline.agents"))
	if !ok {
		t.Fatalf("agents header missing: %v", tt.Texts())
	}
	firstRow, ok := tt.Find("task-a")
	if !ok {
		t.Fatalf("first agent task missing: %v", tt.Texts())
	}
	if firstRow.Y >= 460 {
		t.Fatalf("first agent task laid out outside viewport: %+v (head=%+v)", firstRow, headBefore)
	}
	laterBefore, okLater := tt.Find("task-f")

	// Scroll down inside the agents list body below the header.
	scrollX := firstRow.X + 10
	scrollY := firstRow.Y + firstRow.H/2
	for i := 0; i < 6; i++ {
		tt.Wheel(scrollX, scrollY, 0, 120)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()

	headAfter, ok := tt.Find(i18n.T("gotta.outline.agents"))
	if !ok {
		t.Fatalf("agents header disappeared after scrolling agents list: %v", tt.Texts())
	}
	if headAfter.Y != headBefore.Y {
		t.Fatalf("agents header Y moved on scroll: before=%v after=%v", headBefore.Y, headAfter.Y)
	}
	// Verify the list below actually scrolled.
	if afterRow, ok := tt.Find("task-a"); ok && afterRow.Y >= firstRow.Y {
		t.Fatalf("agent list did not scroll: task-a Y before=%v after=%v", firstRow.Y, afterRow.Y)
	}
	if laterAfter, ok := tt.Find("task-f"); okLater && ok && laterAfter.Y >= laterBefore.Y {
		t.Fatalf("agent list later row did not scroll: task-f Y before=%v after=%v", laterBefore.Y, laterAfter.Y)
	}
}
