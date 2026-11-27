package workspace

import (
	"testing"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
	"gotta/internal/session"
	"gotta/internal/termview"
)

// A program that speaks the status protocol says who it is, what state it
// is in, and what it is waiting on — into its own output, the same channel
// herdr's sidebar reads. That is the strongest thing a pane can be built
// from, so the row is its words and nothing else: the name it chose, the
// state it claimed, its note, and the percentage when it gave one.
func TestAPaneThatSaidSoWearsItsOwnRow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {
		State: "blocked", App: "codex", Kind: "permission", Msg: "approve?", Progress: 40}}

	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "codex" || a.state != "blocked" || !a.told {
		t.Fatalf("the program's own word never reached the row: %+v", a)
	}
	if a.msg != "approve? · 40%" {
		t.Fatalf("the row lost what it is doing or how far along: %q", a.msg)
	}
	for _, r := range w.navAgentEntries() {
		if r.name == "codex" && r.screen {
			t.Fatalf("a program that spoke for itself is listed as a guess: %+v", r)
		}
	}
}

// Being told beats being read. The rules can mistake a border for a
// permission prompt; the program cannot be mistaken about its own work, so
// where the two disagree the screen is the one that is overruled.
func TestTheProgramsOwnWordBeatsWhatItsScreenLooksLike(t *testing.T) {
	testStore(t)
	w := newWS(t)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneRule = map[*PaneNode]agentrules.Hit{leaf: {
		Agent: "codex", State: "blocked", RuleID: "gotta_menu_awaits_a_key", Priority: 550}}
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {State: "working", App: "pi"}}

	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "pi" || a.state != "working" || !a.told {
		t.Fatalf("a guess about the screen outranked the program: %+v", a)
	}
}

// A report that names nobody — a program that says working and leaves the
// subject out — is still the truth about the state. The screen's read of
// which program this is fills the name, since that is the one thing the
// report declined to say.
func TestAStateThatNamedNobodyTakesTheScreensName(t *testing.T) {
	testStore(t)
	w := newWS(t)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneRule = map[*PaneNode]agentrules.Hit{leaf: {Agent: "codex", State: "idle"}}
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {State: "working"}}

	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "codex" || a.state != "working" || !a.told {
		t.Fatalf("a nameless report lost its subject or its state: %+v", a)
	}
}

// A record with no state is not a row, and a report that named nobody with
// nothing on the screen to say who it was is a colour without a subject:
// no row is invented out of either.
func TestNothingSaidIsNoRow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {App: "pi", Progress: -1}}
	if a := w.navAgentFor(tab, leaf); a != nil {
		t.Fatalf("a program that named a state of nothing wears a row: %+v", a)
	}
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {State: "working"}}
	if a := w.navAgentFor(tab, leaf); a != nil {
		t.Fatalf("a nameless state with nothing on screen became %q", a.name)
	}
}

// A blocked program that said only what it waits on still says something:
// "permission" is the difference between a red dot and an actionable one.
func TestAReportWithOnlyAKindSaysWhatItWaitsOn(t *testing.T) {
	a, ok := toldAgent(session.ProgramStatus{State: "blocked", App: "codex", Kind: "auth"}, "")
	if !ok || a.msg != "auth" {
		t.Fatalf("a blocked report with no note said nothing: %+v", a)
	}
	// Its title is the other place a program writes what it is on.
	if a, _ := toldAgent(session.ProgramStatus{State: "working", App: "pi", Title: "π - gotta"}, ""); a.msg != "π - gotta" {
		t.Fatalf("the report's own title was dropped: %+v", a)
	}
}

// The list's order says what needs a person, and inside one state the rows
// the program spoke come before the ones this app recognised — a guess
// should not sit above a statement.
func TestToldRowsSitAboveOnesReadOffTheScreen(t *testing.T) {
	told := navAgentEntry{name: "pi", state: "working"}
	guessed := navAgentEntry{name: "codex", state: "working", screen: true}
	if !navAgentLess(told, guessed) || navAgentLess(guessed, told) {
		t.Fatal("a row read off pixels outranked one the program spoke")
	}
}

// What a program takes back leaves the row with it: a clear, or the
// program exiting, and the pane falls back to what its screen shows rather
// than wearing a state nobody claimed any more.
func TestWhatTheProgramTookBackLeavesTheRow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	leaf := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{}}}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneRule = map[*PaneNode]agentrules.Hit{leaf: {Agent: "claude", State: "blocked"}}
	w.keepTold([]*PaneNode{leaf}, map[*PaneNode]session.ProgramStatus{
		leaf: {State: "working", App: "claude"}})
	if a := w.navAgentFor(tab, leaf); a == nil || a.state != "working" || !a.told {
		t.Fatalf("the poll's report did not reach the row: %+v", a)
	}
	w.keepTold([]*PaneNode{leaf}, nil) // the program cleared its record
	if a := w.navAgentFor(tab, leaf); a == nil || a.state != "blocked" || a.told {
		t.Fatalf("a cleared record left the row claiming the program's state: %+v", a)
	}
	// A pane that left the window leaves the answer with it.
	w.keepTold([]*PaneNode{leaf}, map[*PaneNode]session.ProgramStatus{
		leaf: {State: "working", App: "claude"}})
	w.keepTold(nil, nil)
	if _, ok := w.paneTold[leaf]; ok {
		t.Fatal("a pane gone from the window kept its report")
	}
}

// A client pane whose core carries a state but names nobody — the shape an
// older core leaves — still has its program's own words, which the same
// bytes gave this terminal as gave the core. The row keeps the agent rather
// than falling back to "shell".
func TestAClientPaneWhoseCoreNamedNobodyStillHeardItsProgram(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: ""}, nil, &fakeHC{terms: []hc.Terminal{{
		Address: "t9", State: "live", Reported: true,
		Status:     &hc.Status{State: "working"},
		Foreground: &hc.Foreground{Name: "pwsh.exe"}}}})
	w.srcs.add(src)
	leaf := &PaneNode{
		Leaf:   &termview.Pane{Sess: &session.Session{}, HCTerminal: "t9"},
		Source: src.Key()}
	tab := &Tab{Root: leaf, Focused: leaf}
	w.Tabs = append(w.Tabs, tab)
	w.paneTold = map[*PaneNode]session.ProgramStatus{leaf: {State: "blocked", App: "codex", Msg: "approve?"}}

	a := w.navAgentFor(tab, leaf)
	if a == nil || a.name != "codex" || a.state != "blocked" || a.msg != "approve?" {
		t.Fatalf("a core that dropped the name took the agent's own words with it: %+v", a)
	}
}
