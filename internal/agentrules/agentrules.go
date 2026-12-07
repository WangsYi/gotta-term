// Package agentrules answers "which coding agent is on this screen, and
// what does it say it is doing" — with herdr's own rules, not our guesses.
//
// The rules are data upstream publishes at https://herdr.dev/agent-detection/
// (one TOML per agent, plus an index) and which herdr's core keeps fresh on
// the machine. scripts/refresh-agent-rules.py copies them into this package
// at release time and reduces them to rules.json, which is what gets
// embedded; the TOMLs stay next to it so a reviewer reads exactly what
// upstream wrote. A rule is a screen pattern: pi's own file calls
// ⠋ Working on a line of its own "working", and claude's calls a footer of
// "enter to confirm · esc to cancel" with a task panel under it "blocked".
// That is a far better basis than the one I first reached for — a scan of
// process names, which could not tell pi from any other node process and
// could say nothing at all about what it was doing.
//
// Two honest limits:
//
//   - A rule only speaks for the regions it names. The refresh step drops
//     the ones we cannot see (osc_title, osc_progress, and the prompt-marker
//     regions that need shell-integration marks we do not have), so a rule
//     never runs against the wrong text. An agent with only such rules is
//     simply not detected here.
//   - Nothing matches when nothing is on screen. An agent sitting idle with
//     no signature is unknown, not "working" — saying otherwise is how a
//     status becomes noise.
package agentrules

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gotta/internal/config"
)

//go:embed rules.json
var bundled []byte

// extrasFS holds our own additions to upstream's files — see Local rules.
//
//go:embed extras
var extrasFS embed.FS

// Node is one matcher in a rule's tree. Within a node every key present
// must hold (they are ANDed); a contains list is AND too — upstream's
// agy/permission_prompt asks for "navigate" and "tab amend" together —
// while a list of line_regex patterns is alternatives, and any/all/not
// spell themselves out.
type Node struct {
	Contains  []string   `json:"contains"`
	Regex     stringList `json:"regex"`
	LineRegex []string   `json:"line_regex"`
	Any       []Node     `json:"any"`
	All       []Node     `json:"all"`
	Not       []Node     `json:"not"`

	lc []string // Contains folded for the match: see allContains
}

// Rule is one [[rules]] entry, kept as upstream wrote it.
type Rule struct {
	ID       string `json:"id"`
	State    string `json:"state"` // working | blocked | idle | unknown
	Priority int    `json:"priority"`
	Region   string `json:"region"`

	// Pointers, so "upstream said false" is told apart from "upstream did
	// not mention it": with plain bools both decode to false, and the
	// second one means show, not hide.
	VisibleWorking *bool `json:"visible_working"`
	VisibleBlocker *bool `json:"visible_blocker"`
	VisibleIdle    *bool `json:"visible_idle"`

	// bad marks a rule carrying a pattern this engine cannot run. It is
	// skipped and Err() says so: one unreadable pattern in one agent's file
	// must not blind the sidebar about every other agent.
	bad bool
	// SkipStateUpdate marks a rule that informs other rules but must not
	// move the reported state on its own; such a rule never wins.
	SkipStateUpdate bool `json:"skip_state_update"`

	Contains  []string   `json:"contains"`
	Regex     stringList `json:"regex"`
	LineRegex []string   `json:"line_regex"`
	Any       []Node     `json:"any"`
	All       []Node     `json:"all"`
	Not       []Node     `json:"not"`

	lc []string // Contains folded for the match: see allContains
}

// stringList is a pattern that upstream writes one way in some files and
// another way in others: `regex = '…'` in pi.toml, `regex = ['…', '…']` in
// claude's. A plain string field refused the whole bundle over it — every
// agent silently undetected — so both spellings decode to the same list.
type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		var many []string
		if err := json.Unmarshal(b, &many); err != nil {
			return err
		}
		*l = many
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*l = []string{one}
	return nil
}

// Agent is one agent's file.
type Agent struct {
	ID      string `json:"id"`
	File    string `json:"file"`
	Version string `json:"version"`
	// MinEngineVersion is what upstream's engine the file was written for
	// reports. We do not gate on it: the vocabulary implemented here
	// (contains, regex, line_regex, any/all/not, and the regions in
	// regionText) has not changed between those versions, and a rule that
	// needs a region we cannot see was already dropped by the refresh
	// step. Gating here would silently delete the title rules — the most
	// trustworthy ones — over a number.
	MinEngineVersion int      `json:"min_engine_version"`
	Aliases          []string `json:"aliases"`
	SHA256           string   `json:"sha256"`
	Rules            []Rule   `json:"rules"`
}

// Bundle is the embedded set, with the provenance a person asks for when a
// badge looks wrong: where it came from, when, and which version each agent
// is at.
type Bundle struct {
	Source        string  `json:"source"`
	SchemaVersion int     `json:"schema_version"`
	FetchedAt     string  `json:"fetched_at"`
	Agents        []Agent `json:"agents"`
}

// Screen is everything a rule may look at. Title stays empty until the
// terminal's OSC title is carried down here; no bundled rule may rely on it
// in the meantime, because the refresh step drops the ones that would.
type Screen struct {
	// Text is what a person can see: the terminal's rows, not its
	// history. Rules over the screen regions read this.
	Text string
	// Title is the window title the program last set (OSC 0/2), "" when
	// it never set one. Rules over osc_title read it.
	Title string
	// Fullscreen says a program owns the terminal — it is on the alternate
	// screen, not at the shell's own prompt. It is what lets an agent
	// sitting idle at its own prompt still be listed: its rules may say
	// nothing about idleness, but the shell is not what is on screen.
	Fullscreen bool
	// Progress is the last ConEmu / Windows Terminal OSC 9;4 payload
	// ("4;...") emitted by the program, read via osc_progress.
	Progress string
	// KnownAgent is an agent ID or alias confirmed externally (for example
	// from the pane's live process command line). It scopes screen rules
	// to that agent and suppresses negative-priority "working" catch-alls.
	KnownAgent string
	// HasPromptMarks reports whether the terminal carries OSC 133 prompt
	// marks, allowing prompt-marker regions to cut inline streams cleanly.
	HasPromptMarks bool
	// InCommand reports whether a foreground command is running between
	// OSC 133;C and 133;D (as opposed to sitting idle at a shell prompt).
	InCommand bool
	// AfterPrompt holds the screen text since the latest OSC 133 prompt
	// marker (133;C when InCommand, else the current shell prompt).
	AfterPrompt string
}

// Hit is the winning rule.
type Hit struct {
	Agent    string
	State    string
	RuleID   string
	Priority int
}

var (
	loadOnce   sync.Once
	bundle     Bundle
	compileErr string
	// addErr is why a local rules file was skipped, if one was. It joins
	// Err(): a hand-written file that does not parse should say so rather
	// than simply not work.
	addErr string
	// patterns holds every regex in the bundle, compiled once. The rules
	// are static data polled from the sidebar, and a node's patterns are
	// reached by name, so one map beats walking the tree to attach them.
	patterns = map[string]*regexp.Regexp{}
)

// load parses and compiles the bundle once: the rules are static data, and
// this runs on the sidebar's poll.
func load() {
	loadOnce.Do(func() {
		var b Bundle
		if err := json.Unmarshal(bundled, &b); err != nil {
			compileErr = err.Error()
			bundle = b
			return
		}
		// Upstream first, then what we and the person on this machine add
		// over it. A bad extra file is reported by Err and skipped: a
		// typo in a hand-written file must not blind the sidebar about the
		// twenty-two agents upstream does describe.
		if names, err := fs.Glob(extrasFS, "extras/*.json"); err == nil {
			sort.Strings(names)
			for _, n := range names {
				if raw, e := extrasFS.ReadFile(n); e == nil {
					b = b.withFile(raw, n)
				}
			}
		}
		if dir, err := config.Dir(); err == nil {
			b = b.withDir(filepath.Join(dir, "agent-rules"))
		}
		bundle = b
		if e := bundle.compile(); e != "" {
			compileErr = e
		}
	})
}

// Local rules: the bundle is upstream's, and upstream's coverage has gaps
// that are not ours to patch into its files — pi says it is pi only as
// "π" in its window title, which no upstream rule knows. So the bundle is
// merged over, in this order:
//
//  1. rules.json, verbatim from herdr.dev (see the refresh script);
//  2. extras/*.json here, our additions, reviewed like any code;
//  3. %APPDATA%\gotta\agent-rules\*.json, this machine's own.
//
// A later file only ever adds: an alias, or a rule, or a whole agent
// upstream does not list. Nothing subtracts — a machine that quietly
// stopped detecting an agent is a puzzle, not a surprise — and a local
// file that does not parse is reported by Err and skipped, never fatal.
// The format is the same JSON as rules.json, so a person can copy an
// agent's entry out of it and add the line upstream is missing.

// withDir returns the bundle with every *.json in dir folded in, in name
// order. A missing directory is the normal case — most machines never make
// one — and is not a fault.
func (b Bundle) withDir(dir string) Bundle {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return b
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		raw, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			addErr = fmt.Sprintf("%s: %v", n, err)
			continue
		}
		b = b.withFile(raw, n)
	}
	return b
}

// withFile returns the bundle with one file's agents folded in. A file
// whose id upstream already lists adds to it — its aliases join the list,
// its rules join the set — and an id upstream does not list arrives as a
// new agent. The bundle is copied rather than written into, so a test, or a
// settings page trying a file out, cannot reach the one the sidebar reads.
func (b Bundle) withFile(raw []byte, name string) Bundle {
	var extra Bundle
	if err := json.Unmarshal(raw, &extra); err != nil {
		addErr = fmt.Sprintf("%s: %v", name, err)
		return b
	}
	out := b.clone()
	for _, a := range extra.Agents {
		if a.ID == "" {
			continue
		}
		found := false
		for i := range out.Agents {
			if out.Agents[i].ID == a.ID {
				out.Agents[i].mergeInto(a)
				found = true
				break
			}
		}
		if !found {
			out.Agents = append(out.Agents, a)
		}
	}
	return out
}

// clone copies the bundle deeply enough to merge into: the rule trees are
// never rewritten after the load, only the lists that hold them.
func (b Bundle) clone() Bundle {
	out := Bundle{Source: b.Source, SchemaVersion: b.SchemaVersion, FetchedAt: b.FetchedAt}
	out.Agents = make([]Agent, len(b.Agents))
	for i, a := range b.Agents {
		a.Aliases = append([]string(nil), a.Aliases...)
		a.Rules = append([]Rule(nil), a.Rules...)
		out.Agents[i] = a
	}
	return out
}

// mergeInto adds another description of the same agent to this one.
func (a *Agent) mergeInto(b Agent) {
	have := map[string]bool{}
	for _, s := range a.Aliases {
		have[s] = true
	}
	for _, s := range b.Aliases {
		if !have[s] {
			a.Aliases = append(a.Aliases, s)
		}
	}
	rules := map[string]bool{}
	for _, r := range a.Rules {
		rules[r.ID] = true
	}
	for _, r := range b.Rules {
		if !rules[r.ID] {
			a.Rules = append(a.Rules, r)
		}
	}
}

// compile compiles every rule's patterns, and returns the first that would
// not compile.
func (b Bundle) compile() string {
	var first string
	for i := range b.Agents {
		for j := range b.Agents[i].Rules {
			if e := compileRule(&b.Agents[i].Rules[j]); e != "" && first == "" {
				first = e
			}
		}
	}
	return first
}

// Match reads a screen against this bundle. Bundles are values, not a
// global to swap: a test of one fabricated rule set must not be able to
// change what the application sees.
func (b Bundle) Match(s Screen) (Hit, bool) { return b.matchScreen(s, nil) }

// compileRule compiles a rule and its node tree, and returns the first
// pattern that would not compile. Such a pattern drops just its own rule
// (see Rule.bad): upstream writes these against the regex crate, so a
// spelling Go dislikes is a translation problem, not a reason to stop
// detecting anything.
func compileRule(r *Rule) string {
	var fail string
	add := func(s string) {
		if s == "" || r.bad {
			return
		}
		if _, seen := patterns[s]; seen {
			return // compiled already, or remembered as unusable
		}
		re, err := regexp.Compile(goPattern(s))
		if err != nil {
			if fail == "" {
				fail = fmt.Sprintf("%s/%s: %v", r.ID, s, err)
			}
			patterns[s] = nil // remembered as unusable: it never matches
			r.bad = true      // and the rule that carried it is dropped
			return
		}
		patterns[s] = re
	}
	for _, s := range r.Regex {
		add(s)
	}
	for _, s := range r.LineRegex {
		add(s)
	}
	var walk func(ns []Node)
	walk = func(ns []Node) {
		for i := range ns {
			nd := &ns[i]
			nd.lc = fold(nd.Contains)
			for _, s := range nd.Regex {
				add(s)
			}
			for _, s := range nd.LineRegex {
				add(s)
			}
			walk(nd.Any)
			walk(nd.All)
			walk(nd.Not)
		}
	}
	r.lc = fold(r.Contains)
	walk(r.Any)
	walk(r.All)
	walk(r.Not)
	return fail
}

// fold is a contains list as the match reads it. See allContains.
func fold(wants []string) []string {
	if len(wants) == 0 {
		return nil
	}
	out := make([]string, len(wants))
	for i, w := range wants {
		out[i] = strings.ToLower(w)
	}
	return out
}

// re is a compiled pattern by name; nil means it never matches.
func re(s string) *regexp.Regexp { return patterns[s] }

// uEscape matches the escape upstream's regex crate takes and Go's does
// not — \u2801 for a braille spinner, \u{1F600} for an emoji. It is
// rewritten rather than refused because the patterns are upstream's data,
// written against a different engine; the alternative is that a whole
// agent goes quiet over a spelling.
//
// One limit: a pattern that wanted a literal backslash-u would be rewritten
// too. No bundled rule does that, and one added later would show up in this
// package's tests rather than as a badge that stopped appearing.
var uEscape = regexp.MustCompile(`\\u\{?([0-9A-Fa-f]{4,6})\}?`)

// goPattern spells upstream's escapes the way Go's regexp reads them.
func goPattern(s string) string {
	s = stripVerboseFlag(s)
	s = uEscape.ReplaceAllString(s, `\x{$1}`)
	return propAlias.ReplaceAllStringFunc(s, func(m string) string {
		g := propAlias.FindStringSubmatch(m)
		if to, ok := unicodeProps[g[2]]; ok {
			return `\` + g[1] + `{` + to + `}`
		}
		return m // unknown: leave it, and let the compile drop just this rule
	})
}

// stripVerboseFlag removes Rust regex's inline x (ignore-whitespace and #
// comment) flag, which Go's RE2 regexp engine rejects, while normalizing the
// pattern so literal whitespace and comments under x are stripped and escaped
// spaces stay valid in RE2.
func stripVerboseFlag(s string) string {
	if !strings.Contains(s, "(?") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	xStack := []bool{false}
	inClass := false
	classStart := false

	for i := 0; i < len(s); {
		xOn := xStack[len(xStack)-1]
		if inClass {
			switch {
			case s[i] == '\\':
				if i+1 < len(s) {
					if xOn && s[i+1] == ' ' {
						out.WriteString(`\x20`)
						i += 2
					} else {
						r, sz := utf8.DecodeRuneInString(s[i+1:])
						out.WriteByte('\\')
						out.WriteRune(r)
						i += 1 + sz
					}
					classStart = false
				} else {
					out.WriteByte('\\')
					i++
				}
			case xOn && s[i] == '#':
				nl := strings.IndexByte(s[i:], '\n')
				if nl < 0 {
					i = len(s)
				} else {
					i += nl + 1
				}
			case xOn && func() bool {
				r, _ := utf8.DecodeRuneInString(s[i:])
				return unicode.IsSpace(r)
			}():
				_, sz := utf8.DecodeRuneInString(s[i:])
				i += sz
			case s[i] == '[' && i+1 < len(s) && s[i+1] == ':':
				if end := strings.Index(s[i+2:], ":]"); end >= 0 {
					out.WriteString(s[i : i+2+end+2])
					i += 2 + end + 2
					classStart = false
				} else {
					out.WriteByte('[')
					i++
					classStart = false
				}
			case s[i] == '^' && classStart:
				out.WriteByte('^')
				i++
			case s[i] == ']' && !classStart:
				out.WriteByte(']')
				inClass = false
				i++
			default:
				r, sz := utf8.DecodeRuneInString(s[i:])
				out.WriteRune(r)
				i += sz
				classStart = false
			}
			continue
		}

		switch s[i] {
		case '\\':
			if i+1 < len(s) {
				if xOn && s[i+1] == ' ' {
					out.WriteString(`\x20`)
					i += 2
				} else {
					r, sz := utf8.DecodeRuneInString(s[i+1:])
					out.WriteByte('\\')
					out.WriteRune(r)
					i += 1 + sz
				}
			} else {
				out.WriteByte('\\')
				i++
			}
		case '#':
			if xOn {
				nl := strings.IndexByte(s[i:], '\n')
				if nl < 0 {
					i = len(s)
				} else {
					i += nl + 1
				}
			} else {
				out.WriteByte('#')
				i++
			}
		case '(':
			if i+1 < len(s) && s[i+1] == '?' {
				j := i + 2
				for j < len(s) && isRegexFlagByte(s[j]) {
					j++
				}
				if j > i+2 && j < len(s) && (s[j] == ')' || s[j] == ':') {
					if rebuilt, newX, ok := splitVerboseFlags(s[i+2:j], xOn); ok {
						if s[j] == ')' {
							xStack[len(xStack)-1] = newX
							if rebuilt != "" {
								out.WriteString("(?")
								out.WriteString(rebuilt)
								out.WriteByte(')')
							}
						} else {
							xStack = append(xStack, newX)
							if rebuilt != "" {
								out.WriteString("(?")
								out.WriteString(rebuilt)
								out.WriteByte(':')
							} else {
								out.WriteString("(?:")
							}
						}
						i = j + 1
						continue
					}
				}
			}
			xStack = append(xStack, xOn)
			out.WriteByte('(')
			i++
		case ')':
			if len(xStack) > 1 {
				xStack = xStack[:len(xStack)-1]
			}
			out.WriteByte(')')
			i++
		case '[':
			inClass = true
			classStart = true
			out.WriteByte('[')
			i++
		default:
			r, sz := utf8.DecodeRuneInString(s[i:])
			if xOn && unicode.IsSpace(r) {
				i += sz
				continue
			}
			out.WriteRune(r)
			i += sz
		}
	}
	return out.String()
}

func isRegexFlagByte(b byte) bool {
	switch b {
	case 'i', 'm', 's', 'U', 'u', 'x', 'R', '-':
		return true
	default:
		return false
	}
}

func splitVerboseFlags(spec string, curX bool) (rebuilt string, newX bool, ok bool) {
	if strings.Count(spec, "-") > 1 {
		return "", curX, false
	}
	pos, neg, hasNeg := strings.Cut(spec, "-")
	newX = curX
	var keptPos strings.Builder
	for i := 0; i < len(pos); i++ {
		if pos[i] == 'x' {
			newX = true
		} else {
			keptPos.WriteByte(pos[i])
		}
	}
	var keptNeg strings.Builder
	if hasNeg {
		for i := 0; i < len(neg); i++ {
			if neg[i] == 'x' {
				newX = false
			} else {
				keptNeg.WriteByte(neg[i])
			}
		}
	}
	rebuilt = keptPos.String()
	if keptNeg.Len() > 0 {
		rebuilt += "-" + keptNeg.String()
	}
	return rebuilt, newX, true
}

// unicodeProps are the property names Go's regexp does not take — it knows
// general categories (\p{L}), the regex crate also script and derived ones.
// The two uses in the bundle are Alphabetic, and \p{L} is what they mean:
// the pattern wants a word where an agent's model name or status sits.
var unicodeProps = map[string]string{"Alphabetic": "L", "Alpha": "L"}

var propAlias = regexp.MustCompile(`\\([pP])\{([A-Za-z]+)\}`)

// Info reports where the bundled rules came from — the line a person reads
// first when a badge disagrees with what they see.
func Info() (source, fetchedAt string, agents int) {
	load()
	return bundle.Source, bundle.FetchedAt, len(bundle.Agents)
}

// Versions lists the bundled rules by agent and version.
func Versions() []Agent {
	load()
	return bundle.Agents
}

// Err is what kept part of the bundle from working: a pattern Go's regexp
// will not take, or a local rules file that does not parse. "" is the
// normal answer. Anything else names the rule or the file, which is the
// message a person needs when a badge they expected never appeared — GOTTA_DEBUG
// prints the verdict per pane, this says why one could never match.
func Err() string {
	load()
	switch {
	case compileErr != "" && addErr != "":
		return compileErr + "; " + addErr
	}
	if compileErr != "" {
		return compileErr
	}
	return addErr
}

// Match picks the agent whose rule best explains the screen. The highest
// priority wins, the way upstream's engine orders them; ties go to the
// state that needs a person, then to a stable agent and rule order, so the
// answer does not flip between polls.
func Match(s Screen) (Hit, bool) {
	load()
	return bundle.matchScreen(s, nil)
}

// match is the walk. allow narrows the field to certain agents; nil is
// every agent the bundle lists. She keeps the ordering in one place so a
// narrowed answer and a whole-field one cannot disagree about who wins.

func (b Bundle) matchScreen(s Screen, allow func(string) bool) (Hit, bool) {
	if ka := b.resolveKnown(s.KnownAgent); ka != nil && (allow == nil || allow(ka.ID)) {
		return matchKnownAgent(ka, s)
	}
	// Nothing on screen and no title or progress is nothing to read. A title
	// alone is enough to say something: a program that set "Action Required"
	// has spoken whether or not there are rows to read under it.
	if strings.TrimSpace(s.Text) == "" && strings.TrimSpace(s.Title) == "" && strings.TrimSpace(s.Progress) == "" {
		return Hit{}, false
	}
	var cands []cand
	// Each region, and its folded copy, is cut from the screen once: the
	// bundle has a handful of regions, a screen is kilobytes, and asking
	// 135 rules to slice and fold the same text would be 135 copies of work
	// that has already been done.
	regs := map[string][2]string{}
	region := func(name string) (string, string) {
		if got, seen := regs[name]; seen {
			return got[0], got[1]
		}
		text := regionText(name, s)
		got := [2]string{text, strings.ToLower(text)}
		regs[name] = got
		return got[0], got[1]
	}
	// declared is who the pane's own surface names, whether or not one of
	// that agent's rules fitted — a program can identify itself and say
	// nothing about its state.
	var declaredTitle, declaredText []string
	for i := range b.Agents {
		a := &b.Agents[i]
		if allow != nil && !allow(a.ID) {
			continue
		}
		inTitle, inText := namedIn(s.Title, a), namedIn(s.Text, a)
		if inTitle {
			declaredTitle = append(declaredTitle, a.ID)
		}
		if inText {
			declaredText = append(declaredText, a.ID)
		}
		for j := range a.Rules {
			r := &a.Rules[j]
			if r.bad || r.SkipStateUpdate || !visible(r) {
				continue
			}
			if txt, low := region(r.Region); !matchRule(r, txt, low) {
				continue
			}
			cands = append(cands, cand{
				h:          Hit{Agent: a.ID, State: r.State, RuleID: r.ID, Priority: r.Priority},
				titleNamed: inTitle,
				textNamed:  inText,
			})
		}
	}
	// Identity, from the pane's own surface, before anything else. herdr
	// never needs it — it knows what it started — and the rules are written
	// for that world: cline ships a default rule at priority -10 and letta
	// one called "no live state evidence", which are not claims about a
	// screen but fallbacks for a terminal herdr already knows. Read against
	// a bare shell they match anything, and a sidebar that called every
	// pane an agent would be worse than one that says nothing.
	//
	// So an agent row needs the agent named by the pane itself — in the
	// title it set, or in the text it drew — and then only that agent's own
	// rules speak. An agent nobody can name is no agent: the row stays a
	// plain pane. The cost is honest and worth stating: an agent whose UI
	// prints no name and sets no title is never detected here.
	if some := namedBy(cands, func(c cand) bool { return c.titleNamed }); len(some) > 0 {
		return bestOf(some), true
	}
	if some := namedBy(cands, func(c cand) bool { return c.textNamed }); len(some) > 0 {
		return bestOf(some), true
	}
	// Named by the pane but silent in the rules: an agent sitting at its own
	// prompt. Its files may hold no idle rule at all — pi's hold two, both
	// about working — so there is no state to show. What it takes to list it
	// depends on how the pane said its name.
	//
	// A title is the program's own declaration of itself (pi sets "pi";
	// codex sets "⠋ codex"), so it stands on its own. A name seen in the
	// text is weaker evidence — text scrolls, and a shell's own output can
	// quote a name — so listing on that alone also asks that a program hold
	// the alternate screen, which a shell at a prompt does not.
	//
	// Either way the row carries the name with no colour: a person reads
	// "agent, nothing visible happening", not a state nobody observed.
	if len(declaredTitle) > 0 {
		return Hit{Agent: declaredTitle[0]}, true
	}
	if s.Fullscreen && len(declaredText) > 0 {
		return Hit{Agent: declaredText[0]}, true
	}
	return Hit{}, false
}

// namedBy is the field narrowed to candidates whose agent the pane's
// surface attributes, by whichever signal the caller values.
func namedBy(cands []cand, by func(cand) bool) []cand {
	var out []cand
	for _, c := range cands {
		if by(c) {
			out = append(out, c)
		}
	}
	return out
}

// bestOf picks the strongest candidate: upstream's priority, then the
// state that needs a person, then a stable order so the answer cannot
// flip between two polls.
func bestOf(cands []cand) Hit {
	best := cands[0]
	for _, c := range cands[1:] {
		if better(&c.h, &best.h) {
			best = c
		}
	}
	return best.h
}

// visible honours the visible_* flags. Every value upstream ships today is
// true, and a rule that does not mention its own flag is shown: the flags
// say "this one is displayable", they are not a default-deny.
func visible(r *Rule) bool {
	var f *bool
	switch r.State {
	case "working":
		f = r.VisibleWorking
	case "blocked":
		f = r.VisibleBlocker
	case "idle":
		f = r.VisibleIdle
	default:
		return true
	}
	return f == nil || *f
}

// stateRank orders ties: the state that needs a person first.
func stateRank(state string) int {
	switch state {
	case "blocked":
		return 0
	case "working":
		return 1
	case "idle":
		return 2
	}
	return 3
}

func better(a, cur *Hit) bool {
	if a.Priority != cur.Priority {
		return a.Priority > cur.Priority
	}
	if x, y := stateRank(a.State), stateRank(cur.State); x != y {
		return x < y
	}
	if a.Agent != cur.Agent {
		return a.Agent < cur.Agent
	}
	return a.RuleID < cur.RuleID
}

// cand is one rule that fitted the screen, plus whether the pane's own
// surface names the agent that wrote it.
type cand struct {
	h          Hit
	titleNamed bool // the program put its name in the window title
	textNamed  bool // its name appears in what is on screen
}

// namedIn reports whether a text says one of an agent's names — its id or
// an alias like "herdr:claude" — as a word rather than inside one. A name
// embedded in a longer token does not count: "codex.md" in a file listing
// is a filename, not codex saying hello.
func agentNames(a *Agent) []string {
	names := make([]string, 0, 1+len(a.Aliases))
	for _, n := range append([]string{a.ID}, a.Aliases...) {
		if i := strings.LastIndexByte(n, ':'); i >= 0 {
			n = n[i+1:]
		}
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" {
			names = append(names, n)
		}
	}
	return names
}

func (b Bundle) resolveKnown(known string) *Agent {
	known = strings.ToLower(strings.TrimSpace(known))
	if known == "" {
		return nil
	}
	norm := strings.NewReplacer("-", "", "_", "", " ", "").Replace(known)
	for i := range b.Agents {
		a := &b.Agents[i]
		for _, n := range agentNames(a) {
			if n == known || strings.NewReplacer("-", "", "_", "", " ", "").Replace(n) == norm {
				return a
			}
		}
	}
	return nil
}

func matchKnownAgent(a *Agent, s Screen) (Hit, bool) {
	regs := map[string][2]string{}
	var cands []cand
	for j := range a.Rules {
		r := &a.Rules[j]
		if r.bad || r.SkipStateUpdate || !visible(r) || r.Priority < 0 {
			continue
		}
		got, seen := regs[r.Region]
		if !seen {
			txt := regionText(r.Region, s)
			got = [2]string{txt, strings.ToLower(txt)}
			regs[r.Region] = got
		}
		if !matchRule(r, got[0], got[1]) {
			continue
		}
		cands = append(cands, cand{
			h:          Hit{Agent: a.ID, State: r.State, RuleID: r.ID, Priority: r.Priority},
			titleNamed: true,
			textNamed:  true,
		})
	}
	if len(cands) > 0 {
		return bestOf(cands), true
	}
	return Hit{Agent: a.ID, RuleID: "known_process"}, true
}

func namedIn(text string, a *Agent) bool {
	text = strings.ToLower(text)
	if text == "" {
		return false
	}
	for _, n := range agentNames(a) {
		if len(n) < 2 {
			continue // a single letter is not a name, it is a bullet
		}
		for from := 0; ; {
			k := strings.Index(text[from:], n)
			if k < 0 {
				break
			}
			k += from
			if !isWordByte(text, k-1) && !isWordByte(text, k+len(n)) {
				return true
			}
			from = k + len(n)
		}
	}
	return false
}

// isWordByte reports whether the byte at i continues a word: letters,
// digits, the joining punctuation of a file or package name (codex.md,
// opencode_ai), and any non-ASCII lead byte. An index off either end of the
// string is a boundary.
//
// A hyphen is deliberately not a word byte, so pi-backg and pi-memory — the
// names in pi's own extension list — say pi. What keeps a file listing from
// naming an agent is the other half: '.' and '_' join, so codex.md is a
// filename, and a name alone at a shell prompt claims nothing anyway (see
// the identity rule in Match).
func isWordByte(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
		c == '_' || c == '.' || c >= 0x80
}

// regionText cuts the screen down to what a rule is allowed to read. An
// unknown region yields "" — no text, so no match; guessing with the whole
// screen would make a rule fire on lines it never meant to look at.
func regionText(region string, s Screen) string {
	switch {
	case region == "whole_recent":
		return s.Text
	case region == "after_last_horizontal_rule":
		lines := strings.Split(s.Text, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if isRule(lines[i]) {
				return strings.Join(lines[i+1:], "\n")
			}
		}
		return ""
	case region == "osc_title":
		// What the program called itself. The rules over it are the most
		// trustworthy in the bundle: a program wrote the text itself, at
		// the highest priorities — "Action Required" in codex's title
		// means codex wants a person, whatever the screen below says.
		return s.Title
	case region == "osc_progress":
		return s.Progress
	case region == "prompt_box_body":
		body, _ := promptBoxRegions(s.Text)
		return body
	case region == "last_non_empty_above_prompt_box":
		_, above := promptBoxRegions(s.Text)
		return above
	case strings.HasPrefix(region, "bottom_non_empty_lines("):
		return edges(s.Text, n(region), false)
	case strings.HasPrefix(region, "top_non_empty_lines("):
		return edges(s.Text, n(region), true)
	case region == "after_last_prompt_marker":
		if s.Fullscreen {
			return s.Text
		}
		if s.HasPromptMarks {
			return s.AfterPrompt
		}
		return ""
	case region == "before_current_prompt_marker" || region == "whole_recent_without_current_prompt_marker":
		if s.Fullscreen {
			return stripTrailingComposer(s.Text)
		}
		if s.HasPromptMarks {
			if !s.InCommand {
				return ""
			}
			return stripTrailingComposer(s.AfterPrompt)
		}
		return ""
	}
	return ""
}

// promptBoxRegions extracts the text framed inside a bottom composer box
// (bounded above and below by horizontal rules) and the last non-empty line
// immediately above that box's top divider.
func promptBoxRegions(text string) (body, above string) {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	if len(lines) == 0 {
		return "", ""
	}
	bot := -1
	nonEmptyBelow := 0
	for i := len(lines) - 1; i >= 0; i-- {
		if isRule(lines[i]) {
			bot = i
			break
		}
		if strings.TrimSpace(lines[i]) != "" {
			nonEmptyBelow++
			if nonEmptyBelow > 4 {
				return "", ""
			}
		}
	}
	if bot <= 0 {
		return "", ""
	}
	top := -1
	hasBody := false
	for i := bot - 1; i >= 0 && bot-i <= 14; i-- {
		if isRule(lines[i]) {
			if hasBody {
				top = i
			}
			break
		}
		if strings.TrimSpace(lines[i]) != "" {
			hasBody = true
		}
	}
	if top < 0 {
		return "", ""
	}
	body = strings.Join(lines[top+1:bot], "\n")
	for i := top - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" || isRule(lines[i]) {
			continue
		}
		above = lines[i]
		break
	}
	return body, above
}

// stripTrailingComposer trims an idle bottom input bar (a `› ` composer prompt
// optionally wrapped by horizontal rules and a short status footer) so working
// fallback rules anchored at `\s*\z` still reach the active status line above.
func stripTrailingComposer(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	if len(lines) == 0 {
		return text
	}
	promptIdx := -1
	nonEmptyAfter := 0
	for i := len(lines) - 1; i >= 0 && len(lines)-i <= 8; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" || isRule(lines[i]) {
			continue
		}
		if t == "›" || strings.HasPrefix(t, "› ") {
			promptIdx = i
			break
		}
		low := strings.ToLower(t)
		if strings.Contains(low, "allow ") ||
			strings.Contains(low, "to confirm") ||
			strings.Contains(low, "to submit") ||
			strings.Contains(low, "to select") ||
			strings.Contains(low, "esc to cancel") ||
			strings.Contains(low, "to interrupt") ||
			strings.Contains(low, "[y/n]") ||
			strings.Contains(low, "yes (y)") ||
			strings.HasSuffix(t, "?") ||
			looksNumberedChoice(t) {
			return text
		}
		nonEmptyAfter++
		if nonEmptyAfter > 3 {
			return text
		}
	}
	if promptIdx <= 0 {
		return text
	}
	cut := promptIdx
	if cut > 0 && isRule(lines[cut-1]) {
		cut--
	}
	out := strings.TrimRight(strings.Join(lines[:cut], "\n"), "\r\n")
	if out == "" {
		return text
	}
	return out
}

func looksNumberedChoice(s string) bool {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(s) && s[i] == '.' && (s[i+1] == ' ' || s[i+1] == '\t')
}

// n pulls the count out of bottom_non_empty_lines(12).
func n(region string) int {
	a := strings.IndexByte(region, '(')
	b := strings.IndexByte(region, ')')
	if a < 0 || b < a {
		return 0
	}
	var v int
	for _, c := range region[a+1 : b] {
		if c < '0' || c > '9' {
			return 0
		}
		v = v*10 + int(c-'0')
	}
	return v
}

// edges takes the first or last n non-empty lines: what an agent's TUI
// keeps redrawing is at one edge, and the whole scrollback would let an old
// spinner outlive its run.
func edges(text string, n int, top bool) string {
	if n <= 0 {
		return ""
	}
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if top {
			if len(keep) < n {
				keep = append(keep, l)
			} else {
				break
			}
		} else {
			keep = append(keep, l)
			if len(keep) > n {
				keep = keep[1:]
			}
		}
	}
	return strings.Join(keep, "\n")
}

// isRule recognises a separator line: the dividers an agent draws around a
// panel, from box-drawing runs to plain dashes.
func isRule(line string) bool {
	t := strings.TrimSpace(line)
	if len([]rune(t)) < 3 {
		return false
	}
	for _, r := range t {
		switch {
		case r == '-' || r == '=' || r == '_':
		case r >= 0x2500 && r <= 0x257F: // box drawing
		case r >= 0x2580 && r <= 0x259F: // block elements
		default:
			return false
		}
	}
	return true
}

// matchRule is the rule's top level: every key it carries must hold. text
// is the region as drawn; lower is the same bytes folded, once per region
// by the caller, for the contains lists.
func matchRule(r *Rule, text, lower string) bool {
	if text == "" {
		return false
	}
	if len(r.Contains) > 0 && !allContains(lower, r.lc) {
		return false
	}
	if len(r.Regex) > 0 && !anyPattern(r.Regex, text) {
		return false
	}
	if len(r.LineRegex) > 0 && !anyLine(r.LineRegex, text) {
		return false
	}
	return matchNodes(r.Any, r.All, r.Not, text, lower)
}

// matchNodes applies the any/all/not of one node or rule.
func matchNodes(any, all, not []Node, text, lower string) bool {
	if len(any) > 0 {
		one := false
		for _, nd := range any {
			if matchNode(nd, text, lower) {
				one = true
				break
			}
		}
		if !one {
			return false
		}
	}
	for _, nd := range all {
		if !matchNode(nd, text, lower) {
			return false
		}
	}
	for _, nd := range not {
		if matchNode(nd, text, lower) {
			return false
		}
	}
	return true
}

// matchNode is the recursive half: every key present must hold.
func matchNode(nd Node, text, lower string) bool {
	if text == "" {
		return false
	}
	if len(nd.Contains) > 0 && !allContains(lower, nd.lc) {
		return false
	}
	if len(nd.Regex) > 0 && !anyPattern(nd.Regex, text) {
		return false
	}
	if len(nd.LineRegex) > 0 && !anyLine(nd.LineRegex, text) {
		return false
	}
	return matchNodes(nd.Any, nd.All, nd.Not, text, lower)
}

// match is a search against the region; a pattern that failed to compile
// (which refuses the bundle anyway) can never match.
func match(re *regexp.Regexp, text string) bool { return re != nil && re.MatchString(text) }

// anyPattern is the alternatives reading of a pattern list: a rule with two
// regexes asks whether either holds.
func anyPattern(pats []string, text string) bool {
	for _, s := range pats {
		if match(re(s), text) {
			return true
		}
	}
	return false
}

// anyLine is the same for line_regex, with each pattern tried line by line
// so an anchored pattern means one line, not the whole screen.
func anyLine(pats []string, text string) bool {
	for _, s := range pats {
		if r := re(s); r != nil && matchLines(r, text) {
			return true
		}
	}
	return false
}

// allContains asks whether the screen carries every phrase a node names.
// It reads the folded pair: upstream spells the same kind of phrase both
// ways across its files — codex's blocker is written "press enter to
// confirm or esc to cancel" while the TUI draws "Press enter to confirm…",
// and weak_blocker wants "do you want to" against a screen saying "Do you
// want to". Compared case-sensitively those rules can never fire, and
// whether a program capitalises the first letter of its own sentence is not
// information. The patterns stay case-sensitive: a regex is written with
// its eyes open.
func allContains(text string, wants []string) bool {
	for _, w := range wants {
		if w != "" && !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// matchLines asks a pattern against each line on its own: an anchored
// pattern like ^⠋ Working$ names one line, and matching it against the
// whole region would make every $ anchor mean "end of the screen".
func matchLines(re *regexp.Regexp, text string) bool {
	for _, l := range strings.Split(text, "\n") {
		if re.MatchString(l) {
			return true
		}
	}
	return false
}
