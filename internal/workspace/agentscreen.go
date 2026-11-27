package workspace

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
	"gotta/internal/session"
	"gotta/internal/termview"
)

// The rules, not the process list, decide which agent a pane is showing.
//
// A process scan can say "a known program is running under this shell" —
// which is not a state, and says nothing at all about an agent installed
// as an npm package that runs inside node.exe. herdr's published rules
// read the screen the way a person does: pi's spinner, claude's permission
// footer, codex's border. Same data, same ranking, so the badge here and
// the one in herdr's own UI disagree as rarely as two readers of one screen
// can.
//
// The screen is the base because that is what the rules describe. Passing
// the scrollback with it would let a "Working..." line from two hundred
// lines ago hold a pane working for the rest of the session.

// paneScreen is what a person can see in a pane: its terminal's rows and
// the title its program chose. An unmounted or dead pane has neither, and
// an empty Screen means the rules have nothing to read — which is an
// unknown, not an idle.
//
// term is the core terminal a client pane streams, nil for a pane the
// window runs. It is here for its title: an attach client sets the console
// title by API, not by OSC, so our emulator holds the shell's title while
// the agent's own words sit in the core's record (that is where
// `π - gotta` lives). herdr's codex rules hang on that title — every
// screen rule it has needs prompt markers we cannot see, so osc_title is
// all that is left — and reading the wrong title is the difference between
// a row that says "codex" and one that says what it is doing.
func paneScreen(tp *termview.Pane, term *hc.Terminal) agentrules.Screen {
	title := ""
	if term != nil {
		title = term.Title
	}
	return paneScreenFromTitle(tp, title)
}

func paneScreenFromTitle(tp *termview.Pane, remoteTitle string) agentrules.Screen {
	sd := readPaneScreen(tp)
	title := sd.title
	if remoteTitle != "" {
		title = remoteTitle
	}
	if sd.visible == "" && title == "" && sd.progress == "" {
		return agentrules.Screen{}
	}
	return agentrules.Screen{
		Text: sd.visible,
		Title: title,
		// A program holding the alternate screen owns the pane; a shell at
		// a prompt does not. The rules weigh a name read off the screen by
		// that difference, so it has to be said.
		Fullscreen:     sd.fullscreen,
		Progress:       sd.progress,
		HasPromptMarks: sd.hasMarks,
		InCommand:      sd.inCommand,
		AfterPrompt:    sd.afterPrompt,
	}
}

type paneScreenSnapshot struct {
	visible     string
	recent      string
	title       string
	fullscreen  bool
	progress    string
	hasMarks    bool
	inCommand   bool
	afterPrompt string
}

// readPaneScreen reads a terminal pane's current visible rows, recent window,
// prompt-marker cuts, OSC 9;4 progress, and alt-screen state.
func readPaneScreen(tp *termview.Pane) paneScreenSnapshot {
	if tp == nil || tp.Sess == nil {
		return paneScreenSnapshot{}
	}
	t := tp.Sess.InitTerm()
	if t == nil {
		return paneScreenSnapshot{}
	}
	_, rows := t.Size()
	if rows <= 0 {
		return paneScreenSnapshot{}
	}
	recLimit := max(rows*4, 200)
	snap := tp.Sess.PromptSnapshot(recLimit)
	lines := strings.Split(snap.Text, "\n")
	visLines := lines
	if len(visLines) > rows {
		visLines = visLines[len(visLines)-rows:]
	}
	afterPrompt := snap.AfterLast
	if afterPrompt != "" {
		afterLines := strings.Split(afterPrompt, "\n")
		capLines := max(rows, 24)
		if len(afterLines) > capLines {
			afterPrompt = strings.TrimRight(strings.Join(afterLines[len(afterLines)-capLines:], "\n"), "\n")
		}
	}
	return paneScreenSnapshot{
		visible:     strings.TrimRight(strings.Join(visLines, "\n"), "\n"),
		recent:      strings.TrimRight(snap.Text, "\n"),
		title:       t.Title(),
		fullscreen:  tp.Sess.Alt(),
		progress:    tp.Sess.OscProgress(),
		hasMarks:    snap.HasMarks,
		inCommand:   snap.InCommand,
		afterPrompt: afterPrompt,
	}
}

func paneScreenTexts(tp *termview.Pane) (visible, recent, title string, fullscreen bool) {
	sd := readPaneScreen(tp)
	return sd.visible, sd.recent, sd.title, sd.fullscreen
}

// screenTitle is the title the rules read: the core's for a pane streaming
// a core terminal, the emulator's otherwise. An attach client sets the
// console title by API rather than by OSC, so our emulator keeps the
// shell's title while the agent's own words — the ones codex's surviving
// rules are written against — sit in the core's record.
func screenTitle(local string, term *hc.Terminal) string {
	if term != nil && term.Title != "" {
		return term.Title
	}
	return local
}

// programSaid is the pane's program speaking for itself: the record it
// wrote into its own output with the Program Status Protocol (OSC 7501),
// which the terminal reads and answers the probe of — mygo keeps that
// record per pane (plugins/terminal/status.go). It is the channel herdr's
// own sidebar reads, so a plain pane running codex, claude or pi can say
// the same three things a herdr pane does: which program, what state, what
// it is waiting on.
//
// Read on the poll worker, never the UI thread: it takes the terminal's
// lock, which the output reader holds while it parses a chunk, and a paint
// that waited on that would stall the window for the length of a parse.
func programSaid(tp *termview.Pane) session.ProgramStatus {
	if tp == nil || tp.Sess == nil {
		return session.ProgramStatus{Progress: -1}
	}
	return tp.Sess.ProgramStatus()
}

// toldAgent turns a program's own report into a row. A report with no name
// is a colour without a subject, so the rules' guess fills it when the
// screen named one and no row is invented otherwise.
func toldAgent(s session.ProgramStatus, guess string) (*navAgent, bool) {
	if !s.Said() {
		return nil, false
	}
	name := s.App
	if name == "" {
		name = guess
	}
	if name == "" {
		return nil, false
	}
	// Its note before its title: both are its words, and the note is the
	// one written for the state now showing.
	msg := s.Msg
	if msg == "" {
		msg = s.Title
	}
	if msg == "" && s.Kind != "" {
		msg = s.Kind // a blocked program that said only what it waits on
	}
	// Above zero: a program that never mentioned progress leaves it at 0 as
	// readily as at -1, and "0%" next to no percentage says the same
	// nothing twice.
	if s.Progress > 0 {
		if msg == "" {
			msg = fmt.Sprintf("%d%%", s.Progress)
		} else {
			msg = fmt.Sprintf("%s · %d%%", msg, s.Progress)
		}
	}
	return &navAgent{name: name, state: s.State, msg: msg, told: true}, true
}

// paneSaid is the worker's sweep of every pane's own report, collected in
// the same pass as the screen rules so one poll answers both.
func paneSaid(ns []*PaneNode) map[*PaneNode]session.ProgramStatus {
	said := map[*PaneNode]session.ProgramStatus{}
	for _, n := range ns {
		if n == nil {
			continue
		}
		tp, _ := n.Leaf.(*termview.Pane)
		s := programSaid(tp)
		if debugRules && s.Said() {
			fmt.Printf("navtold %p state=%s app=%q kind=%q msg=%q progress=%d\n",
				n, s.State, s.App, s.Kind, s.Msg, s.Progress)
		}
		if s.Said() {
			said[n] = s
		}
	}
	return said
}

// keepTold folds one poll's self-reports into what the tree reads. Only
// the UI thread gets here, from the poll's post. There is no hold-over as
// the screen rules have: the terminal keeps a program's record until that
// program clears it or exits, so an absent one is an answer rather than a
// read that failed.
func (w *Workspace) keepTold(screened []*PaneNode, told map[*PaneNode]session.ProgramStatus) {
	if w.paneTold == nil {
		w.paneTold = map[*PaneNode]session.ProgramStatus{}
	}
	for _, n := range screened {
		if s, ok := told[n]; ok {
			w.paneTold[n] = s
			continue
		}
		delete(w.paneTold, n)
	}
	for n := range w.paneTold {
		if !slices.Contains(screened, n) {
			delete(w.paneTold, n)
		}
	}
}

type panePollHint struct {
	srcKey     string
	addr       string
	termTitle  string
	reported   bool
	agent      string
	state      string
	needsTask  bool
	skipScreen bool
}

type hcTaskTarget struct {
	src    *herdrSource
	srcKey string
	addr   string
	agent  string
	state  string
}

func hcTaskKey(srcKey, addr string) string {
	return srcKey + "\x00" + addr
}

// collectPaneAgentInfo gathers screen-rule matches, OSC 7501 reports and
// live screen tasks for all panes off the UI thread. hints was snapshotted
// on the UI thread before launching the worker so nothing touches w state.
func collectPaneAgentInfo(ns []*PaneNode, hints map[*PaneNode]panePollHint) (
	hits map[*PaneNode]agentrules.Hit,
	told map[*PaneNode]session.ProgramStatus,
	tasks map[*PaneNode]string,
	hcTasks map[string]string,
	covered map[string]bool,
) {
	hits = map[*PaneNode]agentrules.Hit{}
	told = map[*PaneNode]session.ProgramStatus{}
	tasks = map[*PaneNode]string{}
	hcTasks = map[string]string{}
	covered = map[string]bool{}
	parent, procNames := snapshotProcs()
	for _, n := range ns {
		if n == nil {
			continue
		}
		hint := hints[n]
		if hint.skipScreen {
			continue
		}
		tp, _ := n.Leaf.(*termview.Pane)
		sd := readPaneScreen(tp)
		visible, recent, fullscreen := sd.visible, sd.recent, sd.fullscreen
		title := sd.title
		if hint.termTitle != "" {
			title = hint.termTitle
		}
		known := ""
		if tp != nil && tp.Sess != nil && !tp.Sess.Raw() && tp.Sess.InlineSSH() == nil {
			known = agentUnderTree(tp.Sess.Pid(), parent, procNames)
		}
		var h agentrules.Hit
		var matchOK bool
		if visible != "" || title != "" || sd.progress != "" || known != "" {
			s := agentrules.Screen{
				Text:           visible,
				Title:          title,
				Fullscreen:     fullscreen,
				Progress:       sd.progress,
				KnownAgent:     known,
				HasPromptMarks: sd.hasMarks,
				InCommand:      sd.inCommand,
				AfterPrompt:    sd.afterPrompt,
			}
			h, matchOK = agentrules.Match(s)
			if debugRules {
				fmt.Printf("navrule %p rows=%d alt=%v known=%q marks=%v cmd=%v prog=%q title=%q text=%q -> %+v ok=%v\n",
					n, strings.Count(s.Text, "\n")+1, s.Fullscreen, s.KnownAgent, s.HasPromptMarks, s.InCommand, s.Progress, s.Title,
					tail(s.Text, 160), h, matchOK)
			}
			if matchOK {
				hits[n] = h
			}
		}
		ps := programSaid(tp)
		if debugRules && ps.Said() {
			fmt.Printf("navtold %p state=%s app=%q kind=%q msg=%q progress=%d\n",
				n, ps.State, ps.App, ps.Kind, ps.Msg, ps.Progress)
		}
		if ps.Said() {
			told[n] = ps
		}

		agent, state, needsTask := "", "", false
		switch {
		case hint.reported:
			agent, state, needsTask = hint.agent, hint.state, hint.needsTask
		case ps.Said():
			agent = ps.App
			if agent == "" && matchOK {
				agent = h.Agent
			}
			state = ps.State
			needsTask = ps.Msg == "" && ps.Title == ""
		case matchOK:
			agent, state, needsTask = h.Agent, h.State, true
		}
		if hint.srcKey != "" && hint.addr != "" && visible != "" {
			covered[hcTaskKey(hint.srcKey, hint.addr)] = true
		}
		if !needsTask || agent == "" {
			continue
		}
		if task := extractAgentTask(visible, recent, agent, state); task != "" {
			tasks[n] = task
			if hint.srcKey != "" && hint.addr != "" {
				hcTasks[hcTaskKey(hint.srcKey, hint.addr)] = task
			}
		}
	}
	return hits, told, tasks, hcTasks, covered
}

var (
	reCodexTimer     = regexp.MustCompile(`^(.*?)\s+\((?:[0-9]+[hm]\s+)*[0-9]+s(?:\s+[•·]\s+[^()]*?to interrupt)?\)(?:\s+[•·]\s+[^\r\n]*)?$`)
	rePiBorder       = regexp.MustCompile(`^─+\s+[\x{2800}-\x{28FF}]\s+(.+?)\s+─+$`)
	rePiPlain        = regexp.MustCompile(`^[\x{2800}-\x{28FF}]\s+(.+)$`)
	reClaudeSpin     = regexp.MustCompile(`^\s*[\x{002A}\x{00B7}\x{2722}\x{2733}\x{2736}\x{273B}\x{273D}\x{2800}-\x{28FF}\x{25D0}-\x{25D3}]\s+(.+?…)(?:\s+\(\d+[smh].*)?$`)
	reNumberedChoice = regexp.MustCompile(`(?i)^\s*[›❯>]?\s*(?:\d+\.|yes\b|no\b)`)
	rePromptNumbered = regexp.MustCompile(`^\d+\.(?:\s|$)`)
)

// extractAgentTask derives the current activity (when working/blocked) or
// latest submitted prompt (when done/idle) from an agent terminal screen.
// It keeps Codex/Claude/Pi multi-turn sessions showing the live task rather
// than sticking on the session's first-turn title.
func extractAgentTask(visibleText, recentText, agent, state string) string {
	if visibleText == "" && recentText == "" {
		return ""
	}
	visLines := splitScreenLines(visibleText)
	recLines := visLines
	if recentText != "" {
		recLines = splitScreenLines(recentText)
	}
	switch state {
	case "working":
		for i := len(visLines) - 1; i >= 0; i-- {
			if label, generic := extractWorkingLabel(visLines[i]); label != "" && !generic {
				return label
			}
		}
		if step := extractWorkingStepBullet(recLines); step != "" {
			return step
		}
		prompt, _ := latestSubmittedPrompt(recLines)
		return prompt
	case "blocked":
		return extractBlockerQuestion(visLines)
	default:
		prompt, _ := latestSubmittedPrompt(recLines)
		return prompt
	}
}

func splitScreenLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r\t ")
	}
	return lines
}

func extractWorkingLabel(line string) (label string, generic bool) {
	s := strings.TrimSpace(line)
	if s == "" {
		return "", false
	}
	if m := reCodexTimer.FindStringSubmatch(s); len(m) == 2 {
		low := strings.ToLower(strings.TrimSpace(m[1]))
		if strings.HasPrefix(low, "worked for ") || strings.HasPrefix(low, "reconnect failed") {
			return "", false
		}
		clean := cleanActivityText(m[1])
		return clean, isGenericWorkingLabel(clean)
	}
	if m := rePiBorder.FindStringSubmatch(s); len(m) == 2 {
		clean := cleanActivityText(m[1])
		return clean, isGenericWorkingLabel(clean)
	}
	if m := rePiPlain.FindStringSubmatch(s); len(m) == 2 {
		clean := cleanActivityText(m[1])
		return clean, isGenericWorkingLabel(clean)
	}
	if m := reClaudeSpin.FindStringSubmatch(s); len(m) == 2 {
		clean := cleanActivityText(m[1])
		return clean, isGenericWorkingLabel(clean)
	}
	return "", false
}

func cleanActivityText(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		if r == ' ' || r == '\t' || r == '•' || r == '◦' || r == '*' || r == '·' ||
			r == '✢' || r == '✳' || r == '✶' || r == '✻' || r == '✽' {
			return true
		}
		return (r >= 0x2800 && r <= 0x28FF) || (r >= 0x25D0 && r <= 0x25D3)
	})
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "…")
	s = strings.TrimSuffix(s, "...")
	return strings.TrimSpace(s)
}

func isGenericWorkingLabel(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "working", "thinking", "loading", "running", "generating", "responding":
		return true
	}
	return false
}

func extractWorkingStepBullet(lines []string) string {
	start := 0
	if _, idx := latestSubmittedPrompt(lines); idx >= 0 {
		start = idx + 1
	}
	if start >= len(lines) {
		return ""
	}
	sub := lines[start:]
	sawProse := false
	for i := len(sub) - 1; i >= 0; i-- {
		raw := sub[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isPromptChromeLine(trimmed) {
			continue
		}
		if _, _, ok := parsePromptLine(raw); ok {
			continue
		}
		if _, isTimer := extractWorkingLabel(raw); isTimer || strings.Contains(strings.ToLower(trimmed), "to interrupt)") {
			continue
		}
		if strings.HasPrefix(raw, "  ") && !strings.HasPrefix(trimmed, "└") &&
			!strings.HasPrefix(trimmed, "├") && !strings.HasPrefix(trimmed, "│") &&
			!strings.HasPrefix(trimmed, "Worked for ") {
			sawProse = true
			continue
		}
		if strings.HasPrefix(raw, "• ") || strings.HasPrefix(raw, "◦ ") {
			if sawProse {
				return ""
			}
			label := cleanActivityText(raw)
			low := strings.ToLower(label)
			if label == "" || isGenericWorkingLabel(label) ||
				strings.HasPrefix(low, "worked for ") ||
				strings.HasPrefix(low, "tip:") ||
				strings.HasPrefix(low, "queued follow-up") ||
				strings.HasPrefix(low, "messages to be submitted") ||
				utf8.RuneCountInString(label) > 140 {
				continue
			}
			return label
		}
	}
	return ""
}

func extractBlockerQuestion(lines []string) string {
	sawFooterOrChoice := false
	checked := 0
	for i := len(lines) - 1; i >= 0; i-- {
		s := strings.TrimSpace(lines[i])
		if s == "" || isPromptChromeLine(s) || strings.HasPrefix(s, "───") {
			continue
		}
		if isBlockerFooter(s) || reNumberedChoice.MatchString(lines[i]) {
			sawFooterOrChoice = true
			continue
		}
		if !sawFooterOrChoice {
			continue
		}
		checked++
		if checked > 6 {
			break
		}
		cand := strings.TrimSpace(strings.TrimLeft(s, "•◦>? "))
		if cand == "" {
			continue
		}
		low := strings.ToLower(cand)
		if strings.HasSuffix(cand, "?") ||
			strings.HasPrefix(low, "allow ") ||
			strings.HasPrefix(low, "do you ") ||
			strings.HasPrefix(low, "would you ") ||
			strings.HasPrefix(low, "trust ") ||
			strings.HasPrefix(low, "update available") ||
			strings.HasPrefix(low, "folder access") ||
			strings.HasPrefix(low, "mcp server ") {
			return cand
		}
	}
	return ""
}

func isBlockerFooter(s string) bool {
	low := strings.ToLower(s)
	for _, tok := range []string{
		"press enter to", "esc to cancel", "enter to submit", "enter to confirm",
		"enter to select", "enter continue", "tab to amend", "ctrl+e",
		"to navigate", "esc skip",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func latestSubmittedPrompt(lines []string) (string, int) {
	best, bestIdx := "", -1
	for i := 0; i < len(lines); i++ {
		body, _, ok := parsePromptLine(lines[i])
		if !ok {
			continue
		}
		parts := []string{body}
		endIdx := i
		for j := i + 1; j < len(lines) && j-i <= 4; j++ {
			if !strings.HasPrefix(lines[j], "  ") {
				break
			}
			cont := strings.TrimSpace(lines[j])
			if cont == "" || isContinuationBoundary(cont) {
				break
			}
			parts = append(parts, cont)
			endIdx = j
		}
		joined := joinWrappedPromptLines(parts)
		if joined != "" && !isPromptPlaceholder(joined) && hasTurnEvidenceAfter(lines[endIdx+1:]) {
			best, bestIdx = joined, i
		}
		i = endIdx
	}
	return best, bestIdx
}

func parsePromptLine(raw string) (body string, markerOnly, ok bool) {
	trimmed := strings.TrimLeft(raw, " ")
	if len(raw)-len(trimmed) > 2 {
		return "", false, false
	}
	for _, prefix := range []string{"›", "❯"} {
		if !strings.HasPrefix(trimmed, prefix) {
			continue
		}
		rest := strings.TrimPrefix(trimmed, prefix)
		if rest == "" {
			return "", true, false
		}
		if rest[0] != ' ' && rest[0] != '\t' {
			return "", false, false
		}
		body = strings.TrimSpace(rest)
		if body == "" {
			return "", true, false
		}
		if rePromptNumbered.MatchString(body) {
			return "", false, false
		}
		return body, false, true
	}
	return "", false, false
}

func isContinuationBoundary(s string) bool {
	for _, p := range []string{"•", "◦", "└", "├", "─", "⏺", "●", "Worked for ", "Tip:", "[hc]"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return isPromptChromeLine(s)
}

func isPromptChromeLine(s string) bool {
	low := strings.ToLower(s)
	return strings.HasPrefix(low, "[hc]") ||
		strings.Contains(low, "for shortcuts") ||
		strings.Contains(low, "for agents") ||
		strings.HasSuffix(low, "context left") ||
		(strings.Contains(s, " · ") && (strings.Contains(low, "default") || strings.Contains(s, "~")))
}

func joinWrappedPromptLines(parts []string) string {
	out := ""
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if out == "" {
			out = p
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(out)
		first, _ := utf8.DecodeRuneInString(p)
		if last <= 0x7f && first <= 0x7f {
			out += " " + p
		} else {
			out += p
		}
	}
	return out
}

func isPromptPlaceholder(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "ask codex to do anything", "explain this codebase", "implement {feature}":
		return true
	}
	return false
}

func hasTurnEvidenceAfter(rest []string) bool {
	for _, raw := range rest {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, markerOnly, ok := parsePromptLine(raw); ok || markerOnly {
			return true
		}
		trimmed := strings.TrimLeft(raw, " ")
		if strings.HasPrefix(trimmed, "›") || strings.HasPrefix(trimmed, "❯") {
			return true
		}
		if strings.HasPrefix(s, "───") ||
			strings.HasPrefix(s, "• ") ||
			strings.HasPrefix(s, "◦ ") ||
			strings.HasPrefix(s, "⏺ ") ||
			strings.HasPrefix(s, "● ") ||
			strings.HasPrefix(s, "└ ") ||
			strings.HasPrefix(s, "Worked for ") ||
			strings.Contains(strings.ToLower(s), "to interrupt)") {
			return true
		}
	}
	return false
}

// debugRules traces the screen pass under the app's existing debug switch:
// a badge that disagrees with what a person sees needs the screen text and
// the verdict side by side to tell which of the two is wrong.
var debugRules = os.Getenv("GOTTA_DEBUG") != ""

// tail is the end of a string, for a log line that stays readable.
func tail(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	if len(s) <= n {
		return s
	}
	return "\"" + s[len(s)-n:]
}
