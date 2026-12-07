package agentrules

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The rules are upstream's, so these tests read like herdr's own: real
// patterns off the bundled files, and a screen a person actually has in
// front of them. A test that invented its own rule language would only
// prove that we understood our own invention.
//
// Each screen here carries the agent's own name as well as its signature:
// Match asks a pane to say whose it is before it will call it anybody's
// agent, which is what keeps the bundle's catch-all rules off a shell
// prompt. See the identity rule in Match.
func TestTheBundledRulesSayPiIsWorking(t *testing.T) {
	h, ok := Match(Screen{Text: "Pi can explain its own features\nWorking...\n"})
	if !ok {
		t.Fatalf("pi's own spinner matched nothing")
	}
	if h.Agent != "pi" || h.State != "working" {
		t.Fatalf("matched %s/%s, want pi/working (rule %s)", h.Agent, h.State, h.RuleID)
	}
}

// A footer asking for a decision is the state that matters most, and
// claude's file is the fullest example of what "blocked" is made of. The
// title is claude's own — it sets "✳ Claude Code" — and the footer is what
// a person sees when it stops to ask.
func TestAClaudeFooterIsABlockedAgent(t *testing.T) {
	screen := "run a dynamic workflow?\n  1. yes\n  2. no\nesc to cancel\n"
	h, ok := Match(Screen{Title: "✳ Claude Code", Text: screen})
	if !ok {
		t.Fatalf("a permission footer matched nothing: %q", screen)
	}
	if h.Agent != "claude" || h.State != "blocked" {
		t.Fatalf("matched %s/%s, want claude/blocked", h.Agent, h.State)
	}
}

// after_last_horizontal_rule means below the divider, and nothing above
// it: a transcript that scrolled past a prompt must keep saying what is
// under the rule, and a stale "do you want to proceed?" above one must not
// hold the pane blocked for the rest of the session.
func TestARuleAfterTheLastRuleLineReadsOnlyBelowIt(t *testing.T) {
	h, ok := Match(Screen{Title: "Claude Code", Text: "──────────\ndo you want to proceed?\n1. yes\n2. no\nesc to cancel\n"})
	if !ok || h.RuleID != "generic_permission_prompt" {
		t.Fatalf("the permission form below the divider did not read through that rule: %+v", h)
	}
	if h.State != "blocked" {
		t.Fatalf("a permission form read as %s, want blocked", h.State)
	}
}

// Nothing on screen is not an agent: a pane with no signature is unknown,
// and inventing a state for it is how a status becomes noise.
func TestNothingOnScreenIsNoAgent(t *testing.T) {
	for _, s := range []string{"", "   \n\t\n", "\n\n"} {
		if _, ok := Match(Screen{Text: s}); ok {
			t.Fatalf("a blank screen claimed an agent: %q", s)
		}
	}
}

// The refresh step drops rules over regions the engine cannot see. If one
// ever reaches the bundle, it would be evaluated against the whole screen
// and fire on lines it never meant to read — so the invariant is asserted
// where the data is, not only in the script that produced it.
func TestEveryBundledRuleReadsARegionWeCanSee(t *testing.T) {
	for _, a := range Versions() {
		for _, r := range a.Rules {
			if !supportedRegion(r.Region) {
				t.Errorf("%s/%s reads region %q, which the engine cannot see", a.ID, r.ID, r.Region)
			}
		}
	}
	if Err() != "" {
		t.Fatalf("the bundle carries a pattern that will not compile: %s", Err())
	}
}

// With the real bundle, order is what settles two rules that both fit:
// priority first, and a state that needs a person ahead of one that does
// not. These are fabricated, because upstream happens never to ship a tie
// — and a tie is exactly what a future rules file can introduce.
func TestTheHigherPriorityRuleWins(t *testing.T) {
	fixture := func(agents ...Agent) Bundle {
		t.Helper()
		b := Bundle{Agents: agents}
		if e := b.compile(); e != "" {
			t.Fatalf("fixture: %s", e)
		}
		return b
	}
	var b Bundle
	rule := func(agent, id, state string, prio int) Agent {
		return Agent{ID: agent, Rules: []Rule{{
			ID: id, State: state, Priority: prio, Region: "whole_recent",
			Contains: []string{"tick"},
		}}}
	}

	b = fixture(rule("aaa", "idle_rule", "idle", 500), rule("zzz", "blocked_rule", "blocked", 100))
	if h, _ := b.Match(Screen{Text: "tick aaa zzz"}); h.State != "idle" {
		t.Fatalf("the higher priority rule lost: %+v", h)
	}

	b = fixture(rule("aaa", "idle_rule", "idle", 500), rule("zzz", "blocked_rule", "blocked", 500))
	if h, _ := b.Match(Screen{Text: "tick aaa zzz"}); h.State != "blocked" {
		t.Fatalf("equal priority should put the state needing a person first: %+v", h)
	}

	// A not-list is a veto.
	b = fixture(Agent{ID: "pi", Rules: []Rule{{
		ID: "working", State: "working", Priority: 10, Region: "whole_recent",
		Contains: []string{"Working"},
		Not:      []Node{{Contains: []string{"esc to cancel"}}},
	}}})
	if _, ok := b.Match(Screen{Text: "pi Working"}); !ok {
		t.Fatal("the plain working screen stopped matching")
	}
	if _, ok := b.Match(Screen{Text: "pi Working\nesc to cancel"}); ok {
		t.Fatal("a rule's not-list was ignored")
	}

	// bottom_non_empty_lines(2) counts from the bottom: a spinner three
	// screens old is not a run in progress.
	b = fixture(Agent{ID: "pi", Rules: []Rule{{
		ID: "working", State: "working", Priority: 10, Region: "bottom_non_empty_lines(2)",
		Contains: []string{"Working"},
	}}})
	if _, ok := b.Match(Screen{Text: "pi\n⠋ Working\none\ntwo\n"}); ok {
		t.Fatal("a spinner older than the window still counted as working")
	}
	if _, ok := b.Match(Screen{Text: "one\npi ⠋ Working"}); !ok {
		t.Fatal("a spinner inside the window did not count as working")
	}

	// A rule that only informs must not speak.
	b = fixture(Agent{ID: "pi", Rules: []Rule{{
		ID: "hint", State: "working", Priority: 10, Region: "whole_recent",
		Contains: []string{"Working"}, SkipStateUpdate: true,
	}}})
	if _, ok := b.Match(Screen{Text: "pi ⠋ Working"}); ok {
		t.Fatal("a skip_state_update rule moved the state")
	}

	// And a rule upstream marks as not displayable stays silent — upstream
	// writes visible_working = false, which is why the fields are pointers.
	hide := false
	b = fixture(Agent{ID: "pi", Rules: []Rule{{
		ID: "working", State: "working", Priority: 10, Region: "whole_recent",
		Contains: []string{"Working"}, VisibleWorking: &hide,
	}}})
	if _, ok := b.Match(Screen{Text: "pi ⠋ Working"}); ok {
		t.Fatal("a rule upstream marked invisible still showed a state")
	}
}

// The title rules are the bundle's most trustworthy ones: a program wrote
// the text itself. Their priority is what keeps a pane's badge from being
// decided by another agent's guess about a ❯.
func TestATitleASetForItselfIsBelieved(t *testing.T) {
	h, ok := Match(Screen{Title: "⠋ codex — fix the flaky test"})
	if !ok || h.Agent != "codex" || h.State != "working" {
		t.Fatalf("codex's own spinner title read as %+v (ok=%v)", h, ok)
	}
	h, ok = Match(Screen{Title: "codex · Action Required"})
	if !ok || h.Agent != "codex" || h.State != "blocked" {
		t.Fatalf("an Action Required title read as %+v (ok=%v)", h, ok)
	}
	// And a title is enough on its own: an agent waiting on a person in a
	// pane whose screen shows nothing but a prompt still says so.
	if _, ok := Match(Screen{Text: "some old output\n", Title: "codex · Action Required"}); !ok {
		t.Fatal("a title asking for a person was ignored")
	}
	// A program that named itself speaks for the pane. The screen above
	// carries another agent's permission footer, but the title says whose
	// terminal it is, so the state comes from that agent's own rules —
	// upstream tunes those together, and mixing in a second agent's rules
	// for one screen is a case its data was never written for.
	h, ok = Match(Screen{Title: "⠋ codex", Text: "run a dynamic workflow?\n  1. yes\nesc to cancel\n"})
	if !ok || h.Agent != "codex" || h.State != "working" {
		t.Fatalf("the title's owner did not speak for the pane: %+v (ok=%v)", h, ok)
	}
	// Which is also what keeps a generic rule from colonising a pane that
	// declared itself: maki's prompt-box rule (840) reads any ❯, and would
	// call this pane maki idle if a name in the title did not settle it.
	h, ok = Match(Screen{Title: "codex", Text: "❯ \n"})
	if !ok || h.Agent != "codex" {
		t.Fatalf("another agent's generic rule claimed a named pane: %+v (ok=%v)", h, ok)
	}
	// And a signature nobody can attribute claims nothing: a bare spinner
	// in a title is some agent's run, but saying which one is a guess, and a
	// wrong name on a row a person acts on is worse than no row.
	if h, ok := Match(Screen{Title: "⠋"}); ok {
		t.Fatalf("an unnamed spinner title named %s/%s", h.Agent, h.State)
	}
}

// The window helpers are the parts a wrong reading of the rules would
// hide, so they get their own direct look.
func TestTheRegionsCutTheScreenWhereTheySay(t *testing.T) {
	screen := "top\n\nsecond\n\nthird\nlast"
	if got := regionText("bottom_non_empty_lines(2)", Screen{Text: screen}); got != "third\nlast" {
		t.Errorf("bottom 2 = %q, want the last two non-empty lines", got)
	}
	if got := regionText("top_non_empty_lines(2)", Screen{Text: screen}); got != "top\nsecond" {
		t.Errorf("top 2 = %q", got)
	}
	if got := regionText("bottom_non_empty_lines(0)", Screen{Text: screen}); got != "" {
		t.Errorf("a window of 0 should see nothing, got %q", got)
	}
	if got := regionText("osc_title", Screen{Text: screen}); got != "" {
		t.Errorf("a title region returned screen text %q", got)
	}
	if got := regionText("osc_title", Screen{Title: "codex"}); got != "codex" {
		t.Errorf("osc_title = %q, want the title", got)
	}
	if got := regionText("osc_progress", Screen{Text: screen, Title: "x", Progress: "4;3;0"}); got != "4;3;0" {
		t.Errorf("osc_progress = %q, want 4;3;0", got)
	}
	if got := regionText("after_last_horizontal_rule", Screen{Text: "a\n────\nb\n"}); got != "b\n" {
		t.Errorf("below the rule = %q, want %q", got, "b\n")
	}
	if !strings.Contains(regionText("whole_recent", Screen{Text: screen}), "top") {
		t.Error("whole_recent dropped the top of the screen")
	}
}

// supportedRegion asks the engine instead of keeping a list beside it that
// can drift: a region is supported when a screen that has everything —
// text, a prompt box, progress, a title, the alternate screen — yields text.
// A region the engine cannot see answers "", which is what keeps its rule
// mute rather than firing over the whole screen.
func supportedRegion(region string) bool {
	probe := Screen{
		Text:       "prompt line\n────────────────\n❯ box body\n────────────────\nworking line\n[y/n] yes\n",
		Title:      "codex",
		Progress:   "4;3;0",
		Fullscreen: true,
	}
	return regionText(region, probe) != ""
}

// A directory listing is not an agent at work. The bundle carries rules
// that match anything — cline's default at priority -10, letta's "no live
// state evidence" — which are fallbacks for a terminal herdr already knows
// the owner of, not claims about a screen. Read against a shell they match,
// and a sidebar that called every pane an agent would send a person to watch
// something that is not running.
func TestAPlainShellIsNobodySAgent(t *testing.T) {
	plain := "PS C:/Users/dev> dir\n\n" +
		"    Directory: C:/Users/dev\n\n" +
		"Mode                 LastWriteTime         Length Name\n" +
		"----                 -------------         ------ ----\n" +
		"d----        2026-11-16  10:00                .dev\n" +
		"d----        2026-11-16  09:00                work\n" +
		"PS C:/Users/dev> "
	if h, ok := Match(Screen{Text: plain}); ok {
		t.Fatalf("a plain shell was called %s/%s by rule %s", h.Agent, h.State, h.RuleID)
	}
	// And a file that mentions an agent is not that agent: the name has to
	// be the pane's own, not one that scrolled past inside a filename.
	if h, ok := Match(Screen{Text: "codex.md\nnotes-on-pi.txt\nREADME.md\n"}); ok {
		t.Fatalf("file names named an agent: %s/%s", h.Agent, h.State)
	}
}

// An agent at its own prompt is still the agent. pi's file holds two rules
// and both are about working, so an idle pi matches nothing — and a pane
// whose screen says "Pi can explain its own features" while the shell is not
// what owns the terminal is a pi pane, with no state to claim.
func TestAnIdleAgentIsListedWithoutAState(t *testing.T) {
	piScreen := "Pi can explain its own features and look up its docs.\n" +
		"[Skills]\n  btw, computer-use, council-mode\n pi agent \n\u276f \n"
	h, ok := Match(Screen{Text: piScreen, Fullscreen: true})
	if !ok || h.Agent != "pi" || h.State != "" {
		t.Fatalf("the idle agent read %+v (ok=%v), want pi with no state", h, ok)
	}
	// At a shell prompt the same words are not an agent: the shell owns the
	// screen, so a pane that merely mentions pi stays a plain pane.
	if h, ok := Match(Screen{Text: piScreen}); ok {
		t.Fatalf("a shell prompt mentioning %s was called an agent", h.Agent)
	}
}

// A title is the program's own word for itself, so it stands on its own —
// and it is the only way some agents say who they are. pi draws inline, not
// on the alternate screen, and prints no name in its chat view; its title is
// what it offers.
func TestATitleAloneListsAnIdleAgent(t *testing.T) {
	h, ok := Match(Screen{Title: "pi", Text: "\u276f \n deepseek CNY 61.77 \u00b7 ponytail: FULL\n"})
	if !ok || h.Agent != "pi" || h.State != "" {
		t.Fatalf("pi's own title did not list it: %+v (ok=%v)", h, ok)
	}
	// A name only in the text still needs a program that owns the screen.
	if h, ok := Match(Screen{Text: "Pi can explain its own features\n\u276f "}); ok {
		t.Fatalf("a shell quoting %s in its output became an agent", h.Agent)
	}
}

// Our extras are merged over upstream, and the one we ship exists for a
// single observed reason: a pi at rest says "π" in its window title and
// nothing upstream knows that letter. This is the test that would have
// caught the whole gap.
func TestOurExtrasNameTheAgentUpstreamMissed(t *testing.T) {
	if _, ok := Match(Screen{Title: "π - dev", Text: "\u276f \n"}); !ok {
		t.Fatal("pi's own title named nobody — is extras/pi.json merged?")
	}
	// Upstream's name still works, and nothing about the alias invents a
	// state pi's own two rules do not give.
	h, ok := Match(Screen{Title: "π - dev", Text: "\u276f \n"})
	if !ok || h.Agent != "pi" || h.State != "" {
		t.Fatalf("the alias produced %+v (ok=%v), want pi with no state", h, ok)
	}
}

// A person adds a file and the sidebar knows the agent — without a rebuild,
// and without the file being able to take anything away.
func TestAMachineOwnsItsOwnRules(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("myagent.json", `{"agents":[{"id":"myagent","aliases":["My Agent"],
		"rules":[{"id":"running","state":"working","priority":500,
			"region":"whole_recent","contains":["myagent: building"]}]}]}`)

	if _, known := Match(Screen{Text: "myagent: building 41 of 90\n"}); known {
		t.Fatal("the machine's own agent was already known upstream")
	}
	with := bundle.withDir(dir)
	h, ok := with.Match(Screen{Text: "myagent: building 41 of 90\n"})
	if !ok || h.Agent != "myagent" || h.State != "working" {
		t.Fatalf("the local file did not join the bundle: %+v (ok=%v)", h, ok)
	}

	// It adds to an agent upstream lists rather than replacing it: pi keeps
	// its working rules when a local file says more about pi.
	write("pi-extra.json", `{"agents":[{"id":"pi","rules":[
		{"id":"our_idle","state":"idle","priority":10,"region":"whole_recent",
		 "contains":["pi: at rest"]}]}]}`)
	with = bundle.withDir(dir)
	if h, ok := with.Match(Screen{Text: "pi: at rest\n"}); !ok || h.Agent != "pi" || h.State != "idle" {
		t.Fatalf("the local rule for pi did not speak: %+v (ok=%v)", h, ok)
	}
	if h, ok := bundle.Match(Screen{Text: "Pi says it works\nWorking...\n"}); !ok || h.State != "working" {
		t.Fatalf("adding local rules broke what upstream said: %+v (ok=%v)", h, ok)
	}
}

// A typo in a hand-written file is said out loud and skipped: the twenty-two
// agents upstream describes keep working, and Err tells the author which
// file to fix.
func TestABrokenLocalFileIsSaidAndSkipped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "oops.json"), []byte(`{"agents": [`), 0o644); err != nil {
		t.Fatal(err)
	}
	load()
	saved := addErr
	defer func() { addErr = saved }()

	with := bundle.withDir(dir)
	if addErr == "" || !strings.Contains(addErr, "oops.json") {
		t.Fatalf("a file that does not parse went unmentioned: %q", addErr)
	}
	if _, ok := with.Match(Screen{Title: "\u2733 Claude Code", Text: "run a dynamic workflow?\nesc to cancel\n"}); !ok {
		t.Fatal("the broken file took upstream's agents with it")
	}
}

// What is left of codex's rules is the title: herdr writes its screen
// states against prompt markers we cannot see, so a codex badge stands or
// falls on what the program put in its own title — the spinner is working,
// "Action Required" is blocked, anything else is idle.
func TestACodexTitleIsItsState(t *testing.T) {
	cases := []struct {
		title, state string
	}{
		{"codex ⠋ Thinking", "working"},
		{"codex — Action Required", "blocked"},
		{"codex", "idle"},
	}
	for _, c := range cases {
		h, ok := Match(Screen{Title: c.title, Fullscreen: true})
		if !ok || h.Agent != "codex" {
			t.Fatalf("title %q named %q (ok=%v), want codex", c.title, h.Agent, ok)
		}
		if h.State != c.state {
			t.Fatalf("title %q reads %q via %s, want %q", c.title, h.State, h.RuleID, c.state)
		}
	}
}

// codex's blockers and its working fallback are written against the
// prompt-marker regions, and our emulator keeps no prompt marks of its own.
// A program holding the alternate screen owns every row, so the screen IS
// the region there — which is the difference between a codex badge and a
// bare name, since codex sends no OSC title in its TUI at all.
func TestAFullScreenBlockerReadsPastAPromptWeCannotSee(t *testing.T) {
	s := Screen{Fullscreen: true, Text: "  >_ OpenAI Codex (v0.169.0)\n\n› run npm test\n  allow command?"}
	h, ok := Match(s)
	if !ok || h.Agent != "codex" {
		t.Fatalf("the command was not asked about: %+v ok=%v", h, ok)
	}
	if h.State != "blocked" || h.RuleID != "live_strong_blocker" {
		t.Fatalf("reads %q via %s, want blocked via live_strong_blocker", h.State, h.RuleID)
	}
	// The same words in a stream whose prompts we cannot see are a prompt
	// nobody can locate: there the region is empty and the rule is mute.
	if h, ok := Match(Screen{Text: s.Text}); ok && h.State == "blocked" {
		t.Fatalf("a blocker was read off a stream with no prompt to cut at: %+v", h)
	}
}

// The live turn says so in the status line — the timer and the interrupt
// hint — and not in a title: codex's TUI never sets one, so this is the
// only way a working turn becomes a working badge.
func TestAWorkingTurnIsWorkingWithoutATitle(t *testing.T) {
	s := Screen{Fullscreen: true,
		Text: "  >_ OpenAI Codex (v0.169.0)\n\n• Thinking (12s • esc to interrupt)\n"}
	h, ok := Match(s)
	if !ok || h.Agent != "codex" {
		t.Fatalf("the turn was not seen: %+v ok=%v", h, ok)
	}
	if h.State != "working" || h.RuleID != "screen_working_fallback" {
		t.Fatalf("reads %q via %s, want working via screen_working_fallback", h.State, h.RuleID)
	}
}

// Upstream writes some of its phrases lowercase and the TUI draws them with
// a capital — codex's own blocker is written "press enter to confirm or esc
// to cancel", the screen says "Press enter to confirm…". Compared
// case-sensitively those rules can never fire, which is a silent way to
// lose an agent's whole set of screen states. The contains lists read the
// screen folded; the patterns still read it as drawn.
func TestACapitalOnTheScreenIsNotAMissingBlocker(t *testing.T) {
	screens := []Screen{
		{Fullscreen: true, Text: "  >_ OpenAI Codex (v0.169.0)\n\n  Press enter to confirm or esc to cancel\n"},
		{Fullscreen: true, Text: "  >_ OpenAI Codex (v0.169.0)\n\n  Do you want to run this command?\n  ❯ yes\n    no\n"},
	}
	for _, s := range screens {
		h, ok := Match(s)
		if !ok || h.Agent != "codex" {
			t.Fatalf("a codex asking a question named nobody: %+v ok=%v", h, ok)
		}
		if h.State != "blocked" {
			t.Fatalf("codex asking a question reads %q via %s, want blocked (%q)",
				h.State, h.RuleID, s.Text)
		}
	}
}

// The one menu rule we ship. Signed out, choosing a provider, or offering
// an update, codex sits on "Press enter to continue" with one option
// highlighted and nothing moves until a person presses a key — and upstream
// has no rule for any of that, because in herdr the agent is already past
// it. A spinner still rules it out: a turn in flight is not a menu.
func TestACodexMenuIsWaitingOnAPerson(t *testing.T) {
	menu := Screen{Fullscreen: true, Text: "  >_ OpenAI Codex (v0.169.0)\n\n" +
		"  1. Sign in with ChatGPT\n> 2. Provide your own API key\n" +
		"     Pay for what you use\n\n  Press enter to continue\n"}
	h, ok := Match(menu)
	if !ok || h.Agent != "codex" || h.State != "blocked" || h.RuleID != "gotta_menu_awaits_a_key" {
		t.Fatalf("the login menu reads %+v ok=%v, want codex/blocked via the extra", h, ok)
	}
	turn := Screen{Fullscreen: true, Text: "  >_ OpenAI Codex (v0.169.0)\n\n" +
		"> 2. Provide your own API key\n  Press enter to continue\n" +
		"⠋ Thinking (12s • esc to interrupt)\n"}
	if h, ok := Match(turn); ok && h.RuleID == "gotta_menu_awaits_a_key" {
		t.Fatalf("a turn in flight was read as a menu: %+v", h)
	}
}

func TestOscProgressMatchesAgentRules(t *testing.T) {
	// Named kiro/claude/grok screens pick up osc_progress states cleanly.
	h, ok := Match(Screen{Title: "kiro", Progress: "4;3;"})
	if !ok || h.Agent != "kiro" || h.State != "working" || h.RuleID != "osc_progress_working" {
		t.Fatalf("kiro osc_progress read as %+v ok=%v", h, ok)
	}
	h, ok = Match(Screen{KnownAgent: "grok", Progress: "4;1;-1"})
	if !ok || h.Agent != "grok" || h.State != "working" {
		t.Fatalf("grok osc_progress working read as %+v ok=%v", h, ok)
	}
	h, ok = Match(Screen{KnownAgent: "claude", Progress: "4;0"})
	if !ok || h.Agent != "claude" || h.State != "idle" {
		t.Fatalf("claude osc_progress idle read as %+v ok=%v", h, ok)
	}
}

func TestPromptBoxRegionsMatchClaudePromptAndBackgroundWorkers(t *testing.T) {
	idle := Screen{
		Title: "claude",
		Text: "Done updating files.\n" +
			"────────────────────────────────────────\n" +
			"❯ Try \"refactor workspace\"\n" +
			"────────────────────────────────────────\n" +
			"  ? for shortcuts\n",
	}
	if h, ok := Match(idle); !ok || h.Agent != "claude" || h.State != "idle" || h.RuleID != "live_prompt_box" {
		t.Fatalf("claude live_prompt_box read as %+v ok=%v", h, ok)
	}

	bg := Screen{
		Title: "claude",
		Text: "  ✻ Waiting for 2 background agents to finish\n" +
			"────────────────────────────────────────\n" +
			"❯ \n" +
			"────────────────────────────────────────\n" +
			"  ? for shortcuts\n",
	}
	if h, ok := Match(bg); !ok || h.Agent != "claude" || h.State != "working" || h.RuleID != "background_agents_working" {
		t.Fatalf("claude background_agents_working read as %+v ok=%v", h, ok)
	}
}

func TestInlinePromptMarksCutScrollbackAndMuteOnExit(t *testing.T) {
	running := Screen{
		Fullscreen:     false,
		HasPromptMarks: true,
		InCommand:      true,
		KnownAgent:     "codex",
		Text:           "old shell line [y/n]\nPS> codex\n• Working (6s • esc to interrupt)\n",
		AfterPrompt:    "• Working (6s • esc to interrupt)\n",
	}
	h, ok := Match(running)
	if !ok || h.Agent != "codex" || h.State != "working" || h.RuleID != "screen_working_fallback" {
		t.Fatalf("inline running codex read as %+v ok=%v", h, ok)
	}

	exited := Screen{
		Fullscreen:     false,
		HasPromptMarks: true,
		InCommand:      false,
		Text:           "OpenAI Codex\n• Working (6s • esc to interrupt)\n  allow command?\nPS> ",
		AfterPrompt:    "PS> ",
	}
	if h, ok := Match(exited); ok && h.State != "" {
		t.Fatalf("exited shell at prompt leaked stale state: %+v", h)
	}
}

func TestRealCodexComposerBelowWorkingLineStillMatchesWorkingFallback(t *testing.T) {
	s := Screen{
		Fullscreen: true,
		Text: "  >_ OpenAI Codex (v0.169.0)\n\n" +
			"• Working (4s • esc to interrupt)\n\n" +
			"────────────────────────────────────────\n" +
			"› Ask Codex to do anything\n" +
			"────────────────────────────────────────\n" +
			"  GPT-6-Luna default · ~\n",
	}
	h, ok := Match(s)
	if !ok || h.Agent != "codex" || h.State != "working" || h.RuleID != "screen_working_fallback" {
		t.Fatalf("codex working with bottom composer read as %+v ok=%v", h, ok)
	}
}

func TestKnownAgentAppliesRulesWithoutScreenBannerAndSkipsNegativeFallback(t *testing.T) {
	// Banner scrolled off, no OSC title: KnownAgent lets codex's own rules still match.
	s := Screen{
		Fullscreen: true,
		KnownAgent: "codex",
		Text:       "Working on tests...\n\n• Running go test (5s • esc to interrupt)\n",
	}
	h, ok := Match(s)
	if !ok || h.Agent != "codex" || h.State != "working" {
		t.Fatalf("known codex without banner read as %+v ok=%v", h, ok)
	}

	// cline ships default_cline_working at priority -10 (`(?s).+`). Confirm
	// confirming process identity does not fabricate a working state.
	idleCline := Screen{
		KnownAgent: "cline",
		Text:       "cline> awaiting instructions\n",
	}
	h, ok = Match(idleCline)
	if !ok || h.Agent != "cline" || h.State != "" || h.RuleID != "known_process" {
		t.Fatalf("known idle cline read as %+v ok=%v, want neutral known_process", h, ok)
	}
}

func TestGoPatternHandlesVerboseFlag(t *testing.T) {
	multi := "(?imx)^\n  foo   # literal comment with ) and #\n  [\\x20\\t]+bar\n$"
	reMulti, err := regexp.Compile(goPattern(multi))
	if err != nil {
		t.Fatalf("compile multi: %v", err)
	}
	if !reMulti.MatchString("FOO\tbar") || reMulti.MatchString("foo\nbar") {
		t.Fatalf("unexpected match behavior for multi: %q", reMulti.String())
	}

	toggled := "(?x)a b(?-x) c d"
	reToggled, err := regexp.Compile(goPattern(toggled))
	if err != nil {
		t.Fatalf("compile toggled: %v", err)
	}
	if !reToggled.MatchString("ab c d") || reToggled.MatchString("abcd") {
		t.Fatalf("unexpected match behavior for toggled: %q", reToggled.String())
	}

	scoped := "(?x:a b) c"
	reScoped, err := regexp.Compile(goPattern(scoped))
	if err != nil {
		t.Fatalf("compile scoped: %v", err)
	}
	if !reScoped.MatchString("ab c") || reScoped.MatchString("abc") {
		t.Fatalf("unexpected match behavior for scoped: %q", reScoped.String())
	}

	escaped := `(?x)a\ \#b`
	reEscaped, err := regexp.Compile(goPattern(escaped))
	if err != nil {
		t.Fatalf("compile escaped: %v", err)
	}
	if !reEscaped.MatchString("a #b") || reEscaped.MatchString("a#b") {
		t.Fatalf("unexpected match behavior for escaped: %q", reEscaped.String())
	}
}

func TestCopilotSelectionBlockerMatchesWideAndWrappedFooters(t *testing.T) {
	wide := Screen{
		Title: "GitHub Copilot",
		Text:  "  Enter to select · Esc to cancel\n",
	}
	h, ok := Match(wide)
	if !ok || h.Agent != "copilot" || h.State != "blocked" || h.RuleID != "selection_blocker" {
		t.Fatalf("wide copilot selection footer read as %+v ok=%v", h, ok)
	}

	wrapped := Screen{
		Title: "GitHub Copilot",
		Text:  "│ ↑/↓ navigate · Esc to cancel │\n│ Enter to confirm │\n",
	}
	h, ok = Match(wrapped)
	if !ok || h.Agent != "copilot" || h.State != "blocked" || h.RuleID != "selection_blocker" {
		t.Fatalf("wrapped copilot selection footer read as %+v ok=%v", h, ok)
	}

	midWrap := Screen{
		Title: "GitHub Copilot",
		Text:  "  Esc to cancel · e\nnter to select\n",
	}
	h, ok = Match(midWrap)
	if !ok || h.Agent != "copilot" || h.State != "blocked" || h.RuleID != "selection_blocker" {
		t.Fatalf("mid-word wrapped copilot selection footer read as %+v ok=%v", h, ok)
	}
}
