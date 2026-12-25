// Package termview is the terminal pane: a scrollable list of blocks
// (command + output) above the input editor, as Warp's pane. M2 will host
// several per window, so Pane holds all of its state.
package termview

import (
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/complete"
	"gotta/internal/fonts"
	"gotta/internal/history"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/session"
	"gotta/internal/theme"
)

// FontSize is the default terminal and input font size in DIPs (Windows
// Terminal's 12pt = 16 DIPs at 96 DPI).
const FontSize = fonts.DefaultTerminalSize

// Pane is one terminal pane's state.
type Pane struct {
	Sess *session.Session
	Hist *history.History
	Th   *theme.Theme

	ed     *editor.State
	scroll ui.ScrollState
	inputH ui.Handle
	runH   ui.Handle
	listH  ui.Handle
	svcMu  sync.Mutex
	svc    ui.Services

	pasteMu sync.Mutex
	pasteSt pasteState

	cellW, cellH float32
	cols, rows   int

	sel          *session.Block
	selSet       map[*session.Block]bool // multi-block selection
	selAnchor    *session.Block          // shift-range anchor
	bookmarks    map[*session.Block]bool
	filters      map[*session.Block]*blockFilter
	filterOpen   *session.Block
	findOpen     bool
	findScope    *session.Block // nil = every block
	findQ        string
	findInputH   ui.Handle
	copyMode     *copyModeState
	copyModeH    ui.Handle
	banners      []banner
	notified     map[*session.Block]bool
	notifySecs   int
	sticky       bool
	jumpBtn      bool
	blockTops    map[*session.Block]float32
	blockBottoms map[*session.Block]float32
	blockHs      map[*session.Block]*ui.Handle
	doneCh       chan *session.Block
	winFocused   func() bool
	started      time.Time
	slowShown    bool
	linkBlock    string // last Ctrl-hovered link (block menu items)
	linkPath     bool
	lockScroll     bool
	needSnapBottom bool
	blocksOf     func() []*session.Block // test hook

	initOpen  bool // startup block expanded after commands exist
	histOpen  bool
	histItems []history.Entry
	histIdx   int

	complOpen         bool
	compl             *complete.Result
	complIdx          int           // -1: menu open, nothing picked — Enter submits the typed text
	complSeq          int           // stale-result guard for completions-while-typing
	complCh           chan complMsg // background completion results
	hasTermSel        bool
	selDown           bool
	selDownX          float32
	selDownY          float32
	selDragX          float32
	selDragY          float32
	selClicks         int
	lastKeyRepeat     bool
	lastCopyClearsSel bool

	// OnOpenLink handles Ctrl+click on a printed file path; the
	// workspace opens it in the editor.
	OnOpenLink func(link string) bool
	// OnBlank extends the empty-area menu (split/close pane items).
	OnBlank func(m *ui.Menu)
	// OnSubmit fires after the pane's own submit is accepted, for the
	// workspace's synchronize-inputs broadcast.
	OnSubmit func(cmd string)

	// OnFocusRequest is a press on the grid: the pane holding this
	// terminal takes the keyboard. A terminal answers the pointer
	// itself, so the workspace would otherwise never hear the click.
	OnFocusRequest func()

	// OnFocusSettled is that press being released: the workspace
	// repaints here, never mid-drag.
	OnFocusSettled func()

	// OnCopy fires when Copy Mode (or explicit pane copy actions) copies text
	// to the clipboard, allowing the workspace to show feedback toasts.
	OnCopy func(text string)

	searchOpen bool
	searchQ    string

	wasRunning      bool
	paneH           ui.Handle
	inputColH       ui.Handle
	inputRect       ui.Rect // last committed bounds of the input area
	fontFamily      string
	fontSize        float32
	lineHeight      float32
	inputTop        bool // appearance.input.input_mode == pinned_to_top
	waterfall       bool // input follows the last block until it pins
	honorPS1        bool // hide Warp's prompt chips; the shell's own line shows
	autosuggest     bool
	compWhileTyping bool

	dim    bool // workspace: pane unfocused in a split
	wfocus bool // workspace: this pane holds the keyboard focus
}

// New returns a pane on a new session.
func New(th *theme.Theme, cols, rows int) (*Pane, error) {
	sess, err := session.New(cols, rows)
	if err != nil {
		return nil, err
	}
	return NewOn(sess, th)
}

// NewOn returns a pane on an existing session (tests drive it with
// Session.Submit or by typing).
func NewOn(sess *session.Session, th *theme.Theme) (*Pane, error) {
	h, err := history.Open()
	if err != nil {
		h, _ = history.OpenAt("") // in-memory only
	}
	if th == nil {
		th = theme.Dark
	}
	p := &Pane{Sess: sess, started: time.Now(), Hist: h, Th: th, wfocus: true, fontFamily: fonts.Stack, fontSize: FontSize, lineHeight: fonts.DefaultTerminalLineHeight, autosuggest: true, compWhileTyping: true, complCh: make(chan complMsg, 16), doneCh: make(chan *session.Block, 32), notifySecs: 30, sticky: true, jumpBtn: true}
	sess.SetTheme(th.Terminal())
	sess.SetOnChange(p.invalidate)
	sess.SetOnOpenLink(func(l string) bool {
		if p.OnOpenLink != nil {
			return p.OnOpenLink(l)
		}
		return false
	})
	sess.PasteHook = p.onPaste
	sess.KeyHook = p.onTermKey
	sess.OnCopyHook = func(by terminal.CopySource) {
		if by == terminal.CopyUser && p.lastCopyClearsSel {
			p.lastCopyClearsSel = false
			if p.hasTermSel {
				p.hasTermSel = false
				p.invalidate()
			}
		}
	}
	sess.SetOnDone(func(b *session.Block) {
		h.Add(history.Entry{Command: b.Command, Cwd: b.Cwd(), ExitCode: b.ExitCode(), Time: time.Now()})
		if c := strings.TrimSpace(b.Command); c == "clear" || c == "cls" {
			sess.Clear()
		}
		p.doneCh <- b
		p.invalidate()
	})
	sess.SetOnClipboardRequest(func(req terminal.ClipboardRequest) {
		if req.List {
			req.Allow()
			return
		}
		p.addBanner(banner{kind: "clipboard", text: i18n.T("terminal.banner.clipboard_access_blocked") + " " + i18n.T("terminal.banner.clipboard_read_detail"), actions: []bannerAction{
			{label: i18n.T("terminal.banner.allow"), run: req.Allow},
			{label: i18n.T("common.cancel"), run: req.Deny},
		}})
		p.invalidate()
	})
	buf := editor.NewBuffer("")
	buf.SetLanguage(editor.LanguageFor("command.sh"))
	p.ed = &editor.State{
		Buffer:      buf,
		Font:        ui.Font{Family: fonts.Stack, Size: FontSize},
		LineNumbers: editor.LineNumbersOff,
		FitContent:  true,
		NoFolding:   true,
		Label:       i18n.T("gotta.input.label"),
		Placeholder: i18n.T("gotta.input.placeholder"),
		OnInput:     p.inputKey,
		ContextMenu: p.inputMenuExtra,
	}
	return p, nil
}

// ApplySettings pushes the settings-driven style and behavior onto the
// pane: theme, terminal fonts and the feature toggles. th is the
// resolved theme for the current Values.
//
// Panes run bare — the shell's own readline owns the input — so the
// block-mode input editor never mounts here: there is no input position
// to set, no PS1 to honor and no completion popup to drive.

// monoFont returns the pane's active monospace font stack.
func (p *Pane) monoFont() string {
	if p.fontFamily != "" {
		return p.fontFamily
	}
	return fonts.Stack
}

func (p *Pane) ApplySettings(fontFamily string, fontSize, lineHeight float32, cursorBlink, audibleBell, copyOnSelect, dimPanes bool, th *theme.Theme) {
	p.Th = th
	if fontSize <= 0 {
		fontSize = fonts.DefaultTerminalSize
	}
	if lineHeight <= 0 {
		lineHeight = fonts.DefaultTerminalLineHeight
	}
	fam := fonts.MonoStack(fontFamily)
	if p.fontFamily != fam || p.fontSize != fontSize || p.lineHeight != lineHeight {
		p.cellH = 0
	}
	p.fontFamily, p.fontSize, p.lineHeight = fam, fontSize, lineHeight
	cos := terminal.CopyOnSelect(0)
	if copyOnSelect {
		cos = terminal.CopyOnSelectClipboard
	}
	p.Sess.ApplyStyle(session.Style{
		Theme:        th.Terminal(),
		Font:         terminal.Font{Family: fam, Size: fontSize, LineHeight: lineHeight},
		Bell:         audibleBell,
		NoBlink:      !cursorBlink,
		CopyOnSelect: cos,
	})
	if p.ed != nil {
		p.ed.Font = ui.Font{Family: fam, Size: fontSize}
	}
	p.invalidate()
}

// invalidate repaints the pane, from any goroutine.
func (p *Pane) invalidate() {
	p.svcMu.Lock()
	s := p.svc
	p.svcMu.Unlock()
	if s != (ui.Services{}) {
		s.Invalidate()
	}
}

// View builds the pane's element for a frame.
// blankMenu builds the empty-terminal-area context menu.
func (p *Pane) blankMenu(m *ui.Menu) {
	if m.Item(i18n.T("terminal.menu.paste")).Shortcut(ui.Ctrl, ui.KeyV).Chosen() {
		p.Paste()
	}
	m.Separator()
	if m.Item(i18n.T("terminal.keybinding.command_search")).Shortcut(ui.Ctrl, ui.KeyR).Chosen() {
		p.searchOpen = true
		p.searchQ = ""
	}
	if m.Item(i18n.T("terminal.menu.clear_blocks")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyK).Chosen() {
		p.Sess.Clear()
	}
	if m.Item(i18n.T("terminal.keybinding.find_in_terminal")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyF).Chosen() {
		p.openFind(nil)
	}
	if p.OnBlank != nil {
		m.Separator()
		p.OnBlank(m)
	}
}

func (p *Pane) View(c *ui.Context) ui.Element {
	p.drainCompletions()
	c.SetMenuPresentation(ui.PopoverMenus)
	for {
		select {
		case b := <-p.doneCh:
			p.onBlockDone(b)
		default:
			goto done
		}
	}
done:
	p.svcMu.Lock()
	p.svc = c.Services()
	p.svcMu.Unlock()
	c.SetTheme(p.Th.UI())
	p.measure(c)
	t := c.Theme()

	// startup banners: shell error, slow start (Warp's banner strip)
	if e := p.Sess.LastError(); e != "" {
		p.addBanner(banner{kind: "shell-error", text: i18n.T("terminal.banner.shell_could_not_start"), actions: []bannerAction{
			{label: i18n.T("terminal.banner.copy_error"), run: func() { p.writeClip(e) }},
		}})
	}
	if !p.slowShown && len(p.Sess.Blocks()) == 0 && !p.Sess.Exited() && !p.Sess.Started() {
		if time.Since(p.started) > 5*time.Second {
			p.slowShown = true
			p.addBanner(banner{kind: "slow-start", text: i18n.T("terminal.banner.slow_shell_start")})
		}
		c.After(time.Second)
	} else if p.slowShown && p.Sess.Started() {
		// The prompt arrived after the banner did: startup is over.
		for i, b := range p.banners {
			if b.kind == "slow-start" {
				p.banners = append(p.banners[:i], p.banners[i+1:]...)
				break
			}
		}
		p.slowShown = false
	}
	// Never assign math.MaxFloat32 to ScrollState.Y: MyGo v0.10.0's laidOutOrigin
	// subtracts the unclamped scrollY when attaching popover menus/tooltips.
	if p.scroll.Y > p.scroll.MaxY {
		p.scroll.Y = p.scroll.MaxY
	}
	snapNow := p.needSnapBottom
	if p.lockScroll {
		p.scroll.Y = p.scroll.MaxY // stay pinned to the running block's tail
		snapNow = true
	}
	p.needSnapBottom = false
	if p.Sess.Bare() {
		return p.bareView(c, t)
	}
	// live repaint while a block runs (the duration ticks every second,
	// Warp's LIVE_COMMAND_DURATION_REPAINT_INTERVAL)
	if r := p.Sess.Running(); r != nil && r.Running() {
		c.After(time.Second)
	}
	// Full-pane alt screen. A dead runner (EOF, Ctrl+C kill) leaves
	// s.alt reset by the session; a stale alt without a runner falls
	// through to the block layout rather than freezing a dead frame.
	if p.Sess.Alt() {
		if r := p.Sess.Running(); r != nil {
			tv := p.termView(c, r.Term).Fill().Bind(&p.runH)
			if p.wfocus {
				tv.Focus()
			}
			return tv
		}
	}
	blocks := p.Sess.Blocks()
	body := ui.Box(c).Fill()
	// The pane paints the theme's fill behind its transparent terminals;
	// a theme image is drawn in the box's own paint, under the content.
	th := p.Th
	if th != nil && th.BgFill.IsGradient {
		body = body.LinearGradient(th.BgFill.Gradient())
	} else if th != nil {
		body = body.Background(th.Background)
	}
	if th != nil && th.Image != nil {
		body = body.Draw(func(p2 *ui.Painter, r ui.Rect) {
			p2.Image(th.Image, r, ui.Cover)
		})
	}
	body = body.Bind(&p.paneH).PopoverMenu(func(m *ui.Menu) { p.blankMenu(m) })
	// Files dropped from Explorer insert quoted paths into the input.
	if files := body.DroppedFiles(); len(files) > 0 {
		p.insertInput(p.joinPaths(files))
	}
	dragOver := body.FileDragOver()
	body = body.Children(func() {
		ui.Column(c).Fill().Children(func() {
			for i, bn := range p.banners {
				p.bannerView(c, t, bn, i)
			}
			if p.findOpen {
				p.findBar(c, t)
				for _, b := range p.Sess.Blocks() {
					if b.Term.SearchStatus().Searching {
						c.After(100 * time.Millisecond)
						break
					}
				}
			}
			// While a program runs, the running block owns the pane —
			// our input is unmounted (Submit refuses a second command
			// anyway) so inline TUIs take over instead of stacking a
			// second input area under theirs.
			running := p.Sess.Running() != nil
			p.wasRunning = running
			switch {
			case p.inputTop:
				// PinnedToTop: the input first, the newest block right
				// under it (Warp inverts the block list here).
				if !running {
					p.inputView(c)
					ui.Divider(c).Background(t.Border.Alpha(0.6))
				}
				ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).MinHeight(0).FillWidth().ClipY().Bind(&p.listH).Children(func() {
					ui.Column(c).FillWidth().Children(func() {
						for i := len(blocks) - 1; i >= 0; i-- {
							p.blockView(c, blocks[i])
						}
						p.initView(c, len(blocks) > 0)
					})
				})
			case p.waterfall:
				// Waterfall: the input sits right after the last block —
				// at the top while the list is empty, pinned at the
				// bottom once the list fills the pane.
				ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).MinHeight(0).FillWidth().ClipY().Bind(&p.listH).Children(func() {
					ui.Column(c).FillWidth().Children(func() {
						p.initView(c, len(blocks) > 0)
						for _, b := range blocks {
							p.blockView(c, b)
						}
						if !running {
							p.popupView(c)
							p.inputView(c)
						}
						if snapNow {
							ui.Box(c).Size(0, 0).ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
						}
					})
				})
			default:
				ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).MinHeight(0).FillWidth().ClipY().Bind(&p.listH).Children(func() {
					ui.Column(c).FillWidth().Children(func() {
						p.initView(c, len(blocks) > 0)
						for _, b := range blocks {
							p.blockView(c, b)
						}
						if snapNow {
							ui.Box(c).Size(0, 0).ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
						}
					})
				})
				if !running {
					p.popupView(c)
					p.inputView(c)
				}
			}
		})
		// sticky command header over the scroll area's top
		if sb := p.stickyBlock(); sb != nil {
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Children(func() { p.stickyBar(c, t, sb) })
		}
		// sticky command header over the scroll area's top
		if sb := p.stickyBlock(); sb != nil {
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Children(func() { p.stickyBar(c, t, sb) })
		}
		if p.dim {
			// Subtle deepening overlay for inactive panes so dark surfaces stay
			// rich and velvety instead of washing out to milky gray.
			shade := ui.Hex("#000000").Alpha(0.14)
			if !t.Dark {
				shade = ui.Hex("#0F172A").Alpha(0.035)
			}
			ui.Box(c).Absolute().Fill().Background(shade).PassThrough()
		}
		if dragOver {
			ui.Box(c).Absolute().Fill().Border(2, t.Accent)
		}
		p.pasteOverlay(c, t)
	})
	if p.Sess.Exited() {
		// Shell gone: keep the scrollback; Warp shows shell_exited, or
		// shell_exited_prematurely when it died before the first prompt.
		title := i18n.T("terminal.banner.shell_exited")
		if len(p.Sess.Blocks()) == 0 {
			title = i18n.T("terminal.banner.shell_exited_prematurely")
		}
		return ui.Column(c).Fill().Children(func() {
			body.Grow(1)
			ui.Row(c).FillWidth().Gap(10).Padding(10, 14).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBody)).Grow(1)
				if e := p.Sess.LastError(); e != "" {
					ui.Text(c, i18n.T("terminal.banner.copy_error")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.Accent).
						OnClick(func() { p.writeClip(e) }).Cursor(ui.CursorPointer)
				}
			}).Background(t.Surface).BorderWidth(1, 0, 0, 0).BorderColor(t.Border)
		})
	}
	return body
}

// measure learns the cell metrics of the active monospace font and
// resizes the PTY to the pane's cell count.
func (p *Pane) measure(c *ui.Context) {
	if d := os.Getenv("GOTTA_DEBUG"); d != "" {
		b1, b2 := p.paneH.Bounds(c), p.listH.Bounds(c)
		f, _ := os.OpenFile(d, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintf(f, "pane=%v list=%v input=%v running=%v blocks=%d alt=%v exited=%v\n", b1, b2, p.inputColH.Bounds(c), p.Sess.Running() != nil, len(p.Sess.Blocks()), p.Sess.Alt(), p.Sess.Exited())
		f.Close()
	}
	if p.cellH == 0 {
		w, h := c.MeasureText(1e6, ui.Span{Text: "MMMMMMMMMM", Font: p.monoFont(), Size: p.fontSize})
		p.cellW = w / 10
		p.cellH = h
		if p.cellH <= 0 {
			p.cellH = p.fontSize * 1.25
			p.cellW = p.fontSize * 0.6
		}
	}
	b := p.listH.Bounds(c)
	if b.W <= 0 || p.cellW <= 0 {
		return
	}
	cols := int(b.W / p.cellW)
	ph := p.paneH.Bounds(c)
	rows := int(ph.H / p.cellH)
	if cols != p.cols || rows != p.rows {
		p.cols, p.rows = cols, rows
		p.Sess.Resize(cols, rows)
	}
}

// --- blocks ---------------------------------------------------------------

// bareView is a block-free session (ssh or a bare local shell): one
// terminal fills the pane — no blocks, no input editor — and every key
// reaches the process.
// paneMenu adds the pane's own items to a terminal's context menu: the
// terminal knows copy, paste and clear, the pane knows how to split,
// name and close itself. A focused pane and an idle one show the same
// menu, which is what the same right-click should give.
func (p *Pane) paneMenu(m *ui.Menu) {
	if p.OnBlank != nil {
		m.Separator()
		p.OnBlank(m)
	}
}

// termView wraps terminal.View with input observation for pane focus
// tracking, copy/paste repeat gating, and an empty-area popover menu
// overlay carrying the pane actions.
func (p *Pane) termView(c *ui.Context, it *terminal.Terminal) ui.Element {
	tv := terminal.View(c, it)
	// Track Dragged()/DragEnded() in addition to ObserveInput: ObserveInput
	// never receives InputPointerMove, and misses InputPointerUp whenever a
	// large drag selection releases outside tv's bounds.
	dx, dy, held := tv.Dragged()
	_, _, dragEnded := tv.DragEnded()
	if held {
		p.selDown = true
		p.selDragX += dx
		p.selDragY += dy
		if math.Hypot(float64(p.selDragX), float64(p.selDragY)) > 4 {
			p.hasTermSel = true
		}
	} else {
		if dragEnded && math.Hypot(float64(p.selDragX), float64(p.selDragY)) > 4 {
			p.hasTermSel = true
		}
		if p.selDown {
			p.selDown = false
			p.selDragX, p.selDragY = 0, 0
			p.released()
		}
	}
	tv.ObserveInput(p.observeTermInput)
	tv.Children(func() {
		ov := ui.Box(c).Fill()
		if p.hasTermSel {
			ov.PassThrough()
		} else {
			ov.PopoverMenu(func(m *ui.Menu) { p.termMenu(it, m) })
		}
	})
	return tv
}

func (p *Pane) observeTermInput(ev ui.InputEvent) {
	switch ev.Kind {
	case ui.InputKeyDown:
		p.lastKeyRepeat = ev.Repeat
		p.lastCopyClearsSel = ev.Mods == ui.Ctrl && ev.Key == ui.KeyC
		switch {
		case (ev.Mods == ui.Ctrl|ui.Shift || ev.Mods == ui.Super) && ev.Key == ui.KeyA:
			if !p.hasTermSel {
				p.hasTermSel = true
				p.invalidate()
			}
		case (ev.Mods == ui.Ctrl|ui.Shift || ev.Mods == ui.Super) && ev.Key == ui.KeyK:
			if (p.Sess == nil || !p.Sess.Alt()) && p.hasTermSel {
				p.hasTermSel = false
				p.invalidate()
			}
		case ev.Mods == 0:
			switch ev.Key {
			case ui.KeyEnter, ui.KeyBackspace, ui.KeyDelete, ui.KeyEscape, ui.KeyTab,
				ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight:
				if p.hasTermSel {
					p.hasTermSel = false
					p.invalidate()
				}
			}
		}
	case ui.InputText:
		p.lastCopyClearsSel = false
		if p.hasTermSel {
			p.hasTermSel = false
			p.invalidate()
		}
	case ui.InputPointerDown:
		p.lastCopyClearsSel = false
		if ev.Button == 0 {
			p.selDown = true
			p.selDownX, p.selDownY = ev.X, ev.Y
			p.selDragX, p.selDragY = 0, 0
			p.selClicks = ev.Clicks
			extend := ev.Mods&ui.Shift != 0 && p.hasTermSel
			p.hasTermSel = ev.Clicks >= 2 || extend
			p.pressed()
		}
	case ui.InputPointerUp:
		if ev.Button == 0 {
			wasDown := p.selDown
			p.selDown = false
			hadSel := p.hasTermSel
			if wasDown {
				dx, dy := ev.X-p.selDownX, ev.Y-p.selDownY
				if p.selClicks >= 2 || math.Hypot(float64(dx), float64(dy)) > 4 ||
					math.Hypot(float64(p.selDragX), float64(p.selDragY)) > 4 {
					p.hasTermSel = true
				}
			}
			p.selDragX, p.selDragY = 0, 0
			if p.hasTermSel != hadSel || (!p.hasTermSel && wasDown) {
				p.invalidate()
			}
			p.released()
		}
	}
}

func (p *Pane) onTermKey(mods ui.Modifiers, key ui.Key) bool {
	if !p.lastKeyRepeat {
		return false
	}
	switch key {
	case ui.KeyV:
		return mods == ui.Ctrl || mods == ui.Ctrl|ui.Shift || mods == ui.Super
	case ui.KeyC:
		return mods == ui.Ctrl || mods == ui.Ctrl|ui.Shift || mods == ui.Super
	case ui.KeyInsert:
		return mods == ui.Shift || mods == ui.Ctrl
	}
	return false
}

func (p *Pane) termMenu(it *terminal.Terminal, m *ui.Menu) {
	m.Item(i18n.T("terminal.menu.copy")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyC).Disabled(true)
	if m.Item(i18n.T("terminal.menu.paste")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyV).Chosen() {
		p.pasteTerm(it)
	}
	m.Item(i18n.T("terminal.menu.select_all")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyA).Disabled(true)
	m.Separator()
	if m.Item(i18n.T("terminal.menu.clear_terminal")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyK).Disabled(p.Sess != nil && p.Sess.Alt()).Chosen() && it != nil {
		it.ClearScreen()
	}
	if p.Sess != nil && p.Sess.Bare() {
		if m.Item(i18n.T("terminal.keybinding.find_in_terminal")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyF).Chosen() {
			p.OpenFind()
		}
		if m.Item(i18n.T("gotta.copymode.toggle")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyM).Chosen() {
			p.ToggleCopyMode()
		}
	}
	p.paneMenu(m)
}

func (p *Pane) pasteTerm(it *terminal.Terminal) {
	if it == nil {
		return
	}
	if p.Sess != nil && p.Sess.Bare() {
		p.Paste()
		return
	}
	p.svcMu.Lock()
	svc := p.svc
	p.svcMu.Unlock()
	if svc != (ui.Services{}) {
		if text := c_readClip(svc); text != "" {
			it.Paste(text)
		}
	}
}

// pressed is a click landing on the grid: the pane asks for the
// keyboard. The workspace decides which pane has it; a host that does
// not drive focus (a single-pane window) leaves the terminal to it.
func (p *Pane) pressed() {
	if p.OnFocusRequest != nil {
		p.OnFocusRequest()
	}
	p.runH.Focus()
}

// released is that click ending. The repaint happens here rather than on
// the press, which would end a selection drag where it started.
func (p *Pane) released() {
	if p.OnFocusSettled != nil {
		p.OnFocusSettled()
	}
}

// bareMenu is the context menu of a pane running one full-screen
// program: paste, then the pane's own actions. blankMenu's block-scoped
// items have nothing to act on here — a bare pane keeps no blocks.
func (p *Pane) bareMenu(m *ui.Menu) {
	if m.Item(i18n.T("terminal.menu.paste")).Shortcut(ui.Ctrl, ui.KeyV).Chosen() {
		p.Paste()
	}
	if m.Item(i18n.T("terminal.keybinding.find_in_terminal")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyF).Chosen() {
		p.OpenFind()
	}
	if m.Item(i18n.T("gotta.copymode.toggle")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyM).Chosen() {
		p.ToggleCopyMode()
	}
	if p.OnBlank != nil {
		m.Separator()
		p.OnBlank(m)
	}
}

func (p *Pane) bareView(c *ui.Context, t *ui.Theme) ui.Element {
	body := ui.Box(c).Fill()
	if th := p.Th; th != nil && th.Image == nil {
		body = body.Background(th.Background)
	}
	// A bare pane is one full-screen program, so there is no empty area
	// below a prompt for the menu to hang on: the whole pane is the
	// target. Right-click is how a person reaches split and close
	// without leaving the terminal.
	body = body.Bind(&p.paneH).PopoverMenu(func(m *ui.Menu) { p.bareMenu(m) })
	return body.Children(func() {
		if p.InCopyMode() {
			p.copyModeView(c, t)
		} else {
			ui.Column(c).Fill().Children(func() {
				if p.findOpen {
					p.findBar(c, t)
					if it := p.Sess.InitTerm(); it != nil && it.SearchStatus().Searching {
						c.After(50 * time.Millisecond)
					}
				}
				if it := p.Sess.InitTerm(); it != nil {
					ui.Box(c).Grow(1).MinHeight(0).FillWidth().Padding(6, 10).Children(func() {
						tv := p.termView(c, it).Fill().Bind(&p.runH)
						if p.wfocus && !p.findOpen {
							tv.Focus()
						}
					})
				}
			})
		}
		if p.dim {
			// Subtle deepening overlay for inactive panes so dark surfaces stay
			// rich and velvety instead of washing out to milky gray.
			shade := ui.Hex("#000000").Alpha(0.14)
			if !t.Dark {
				shade = ui.Hex("#0F172A").Alpha(0.035)
			}
			ui.Box(c).Absolute().Fill().Background(shade).PassThrough()
		}
		p.pasteOverlay(c, t)
	})
}

func (p *Pane) blockView(c *ui.Context, b *session.Block) {
	t := c.Theme()
	th := p.Th
	failed := !b.Running() && b.ExitCode() != 0
	selected := p.selContains(b)

	if p.blockTops == nil {
		p.blockTops = map[*session.Block]float32{}
		p.blockBottoms = map[*session.Block]float32{}
	}
	if p.blockHs == nil {
		p.blockHs = map[*session.Block]*ui.Handle{}
	}
	if p.blockHs[b] == nil {
		p.blockHs[b] = &ui.Handle{}
	}
	bh := p.blockHs[b]
	box := ui.Box(c).FillWidth().Bind(bh)
	hov := box.Hovered()
	box = box.Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			// header row: cwd + git + duration (Warp's prompt chips)
			head := ui.Row(c).FillWidth().Gap(10).Padding(4, 12, 2, 12).AlignItems(ui.Baseline)
			head.Children(func() {
				ui.Icon(c, icons.Folder).Size(12, 12).TextColor(t.TextMuted)
				if !p.honorPS1 {
					ui.Text(c, shortHome(b.Cwd())).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				}
				if b.GitBranch() != "" {
					ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(t.TextMuted)
					ui.Text(c, b.GitBranch()).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				}
				ui.Spacer(c)
				dur := ui.Text(c, fmtDur(b.Duration())).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				started := i18n.T("terminal.status.started_at", b.Start.Format("15:04:05"))
				if !b.Running() && !b.EndedAt().IsZero() {
					started += "  ·  " + i18n.T("terminal.status.completed_at", b.EndedAt().Format("15:04:05"))
				}
				dur.Tooltip(started)
			})
			head.PopoverMenu(func(m *ui.Menu) { p.promptMenu(m, b) })
			ui.Text(c, b.Command).Font(p.monoFont()).FontSize(p.fontSize).Bold().Padding(1, 12)
			if p.filterOpen == b {
				f := p.filters[b]
				if f == nil {
					f = &blockFilter{}
					p.filters[b] = f
				}
				p.filterEditor(c, t, b)
			}
			if f := p.filters[b]; f != nil && f.Active && f.Query != "" {
				// filtered view: matching lines + omitted count
				lines, omitted := f.filtered(b.Output())
				for _, l := range lines {
					ui.Text(c, l).Font(p.monoFont()).FontSize(p.fontSize).Padding(0, 12).SingleLine()
				}
				if omitted > 0 {
					ui.Text(c, i18n.T("terminal.bookmarks.lines_omitted", omitted)).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(4, 12)
				}
			} else if rows := b.DisplayRows(); rows > 0 && hasOutput(b) {
				tv := p.termView(c, b.Term).FillWidth().Height(float32(rows) * p.cellH)
				if b.Running() {
					tv.Bind(&p.runH)
					if p.wfocus {
						tv.Focus()
					}
				}
				// Ctrl-hover link: Warp's "[Ctrl Click]" tooltip; the
				// block menu gains the link items for this link.
				if lnk, isPath, _ := b.Term.HoveredLink(); lnk != "" {
					p.linkBlock, p.linkPath = lnk, isPath
					tv.Tooltip(i18n.T("terminal.tooltip.modifier_click", "Ctrl"))
				}
			}
		})
		// toolbelt: hovered/selected block's top-right buttons
		if hov || selected {
			ui.Row(c).Absolute().Top(2).Right(8).Gap(2).Padding(1, 4).Background(t.Surface).Radius(4).Children(func() {
				ui.Icon(c, icons.Filter).Size(12, 12).TextColor(t.TextMuted).
					Tooltip(i18n.T("terminal.tooltip.filter_block_output")).
					OnClick(func() { p.toggleFilter(b) }).Cursor(ui.CursorPointer)
				mk := icons.Bookmark
				if p.bookmarks[b] {
					mk = icons.BookmarkFill
				}
				ui.Icon(c, mk).Size(12, 12).TextColor(pickColor(t, p.bookmarks[b])).
					Tooltip(i18n.T("terminal.tooltip.bookmark_block")).
					OnClick(func() { p.toggleBookmark(b) }).Cursor(ui.CursorPointer)
				if b.Running() && p.jumpBtn {
					ui.Icon(c, icons.JumpDown).Size(12, 12).TextColor(t.TextMuted).
						Tooltip(i18n.T("terminal.tooltip.jump_to_block_bottom")).
						OnClick(func() { p.scrollToBlock(b, true) }).Cursor(ui.CursorPointer)
					ui.Icon(c, icons.Lock).Size(12, 12).TextColor(pickColor(t, p.lockScroll)).
						Tooltip(i18n.T("terminal.tooltip.lock_scroll_bottom")).
						OnClick(func() { p.lockScroll = !p.lockScroll; p.invalidate() }).Cursor(ui.CursorPointer)
				}
				ui.Icon(c, icons.More).Size(14, 14).TextColor(t.TextMuted).
					Menu(func(m *ui.Menu) { p.blockMenu(m, b) }).Cursor(ui.CursorPointer)
			})
		}
		// bookmark marker: left edge bar
		if p.bookmarks[b] {
			ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(3).Background(th.Accent)
		}
	})
	if failed {
		box = box.Background(th.Error.Alpha(0.10)).BorderStartWidth(3).BorderColor(th.Error)
	}
	if selected {
		box = box.Border(1.5, th.Accent.Alpha(0.7))
	}
	box.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			p.clickBlock(b, ev.Mods)
		}
		return false // let the terminal's own text selection work
	})
	box.PopoverMenu(func(m *ui.Menu) { p.blockMenu(m, b) })
	if r := bh.Bounds(c); r.H > 0 {
		if p.blockTops == nil {
			p.blockTops = map[*session.Block]float32{}
			p.blockBottoms = map[*session.Block]float32{}
		}
		// content-space Y = committed viewport Y − list top + scroll
		listTop := p.listH.Bounds(c).Y
		p.blockTops[b], p.blockBottoms[b] = r.Y-listTop+p.scroll.Y, r.Y-listTop+p.scroll.Y+r.H
	}
	ui.Divider(c).Background(t.Border.Alpha(0.5))
}

// initView renders the session's startup output: live while no command
// blocks exist (so a slow profile is visible, Warp's initialization
// block), collapsing to a one-line header once the first block lands.
func (p *Pane) initView(c *ui.Context, hasBlocks bool) {
	t := c.Theme()
	it := p.Sess.InitTerm()
	rows := p.Sess.InitRows()
	if it == nil || rows == 0 {
		if !hasBlocks && !p.Sess.Exited() && !p.Sess.Started() {
			ui.Row(c).FillWidth().Padding(10, 12).Children(func() {
				ui.Text(c, i18n.T("gotta.init.starting")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
			})
		}
		return
	}
	expanded := p.initOpen || !hasBlocks
	if hasBlocks {
		chev := "▸"
		if expanded {
			chev = "▾"
		}
		ui.Row(c).FillWidth().Gap(8).Padding(4, 12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.init.title")+" "+i18n.T("gotta.init.lines", rows)+" "+chev).
				TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		}).Cursor(ui.CursorPointer).OnClick(func() {
			p.initOpen = !p.initOpen
			p.invalidate()
		})
	}
	if expanded {
		p.termView(c, it).FillWidth().Height(float32(rows) * p.cellH)
	}
}

func pickColor(t *ui.Theme, on bool) ui.Color {
	if on {
		return t.Accent
	}
	return t.TextMuted
}

// toggleFilter opens/closes a block's filter editor.
func (p *Pane) toggleFilter(b *session.Block) {
	if p.filters == nil {
		p.filters = map[*session.Block]*blockFilter{}
	}
	f := p.filters[b]
	if f == nil {
		f = &blockFilter{}
		p.filters[b] = f
	}
	if p.filterOpen == b {
		p.filterOpen = nil
	} else {
		p.filterOpen = b
	}
	p.invalidate()
}

// promptMenu is Warp's block-header context menu.
func (p *Pane) promptMenu(m *ui.Menu, b *session.Block) {
	if m.Item(i18n.T("terminal.menu.copy_prompt")).Chosen() {
		p.writeClip(b.Command)
	}
	if m.Item(i18n.T("terminal.menu.copy_working_directory")).Chosen() {
		p.writeClip(b.Cwd())
	}
	if b.GitBranch() != "" && m.Item(i18n.T("terminal.menu.copy_git_branch")).Chosen() {
		p.writeClip(b.GitBranch())
	}
}

// blockMenu builds a block's context menu:
// link items when a link is hovered, then the selection-aware items.
func (p *Pane) blockMenu(m *ui.Menu, b *session.Block) {
	if p.linkBlock != "" {
		lnk := p.linkBlock
		if m.Item(i18n.T("terminal.menu.open_link")).Chosen() {
			p.openLink(lnk)
		}
		if p.linkPath && m.Item(i18n.T("terminal.tooltip.open_in_warp")).Chosen() {
			if p.OnOpenLink != nil {
				p.OnOpenLink(lnk)
			}
		}
		if p.linkPath && m.Item(i18n.T("terminal.tooltip.show_containing_folder")).Chosen() {
			p.showInExplorer(lnk)
		}
		if m.Item(i18n.T("terminal.menu.copy_url")).Chosen() {
			p.writeClip(lnk)
		}
		m.Separator()
	}
	multi := len(p.selSet) > 1 && p.selSet[b]
	if !p.selSet[b] {
		p.sel = b
		p.selSet = map[*session.Block]bool{b: true}
		multi = false
	}
	if m.Item(i18n.T("terminal.menu.copy")).Chosen() {
		p.copySelection("block")
	}
	if multi {
		if m.Item(i18n.T("terminal.menu.copy_commands")).Chosen() {
			p.copySelection("command")
		}
	} else {
		if m.Item(i18n.T("terminal.menu.copy_command")).Chosen() {
			p.copySelection("command")
		}
	}
	if m.Item(i18n.T("terminal.menu.copy_output")).Chosen() {
		p.copySelection("output")
	}
	if f := p.filters[b]; f != nil && f.Active {
		if m.Item(i18n.T("terminal.menu.copy_filtered_output")).Chosen() {
			p.copySelection("filtered")
		}
	}
	if m.Item(i18n.T("terminal.menu.insert_into_input")).Chosen() {
		p.insertInput(strings.TrimSpace(p.selText("output")))
	}
	m.Separator()
	if multi {
		if m.Item(i18n.T("terminal.menu.find_within_blocks")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyF).Chosen() {
			p.openFind(b)
		}
		if m.Item(i18n.T("terminal.menu.scroll_to_top_of_blocks")).Chosen() {
			p.scrollToBlock(p.selBlocks()[0], false)
		}
		if m.Item(i18n.T("terminal.menu.scroll_to_bottom_of_blocks")).Chosen() {
			bs := p.selBlocks()
			p.scrollToBlock(bs[len(bs)-1], true)
		}
	} else {
		if m.Item(i18n.T("terminal.menu.find_within_block")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyF).Chosen() {
			p.openFind(b)
		}
		if m.Item(i18n.T("terminal.menu.scroll_to_top_of_block")).Chosen() {
			p.scrollToBlock(b, false)
		}
		if m.Item(i18n.T("terminal.menu.scroll_to_bottom_of_block")).Chosen() {
			p.scrollToBlock(b, true)
		}
	}
	if m.Item(i18n.T("terminal.menu.toggle_block_filter")).Chosen() {
		p.toggleFilter(b)
	}
	if m.Item(i18n.T("terminal.menu.toggle_bookmark")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyB).Chosen() {
		p.toggleBookmark(b)
	}
	m.Separator()
	if m.Item(i18n.T("gotta.menu.reinput")).Chosen() {
		p.reinput()
	}
	if m.Item(i18n.T("terminal.menu.clear_blocks")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyK).Chosen() {
		p.Sess.Clear()
	}
}

// --- input -----------------------------------------------------------------

func (p *Pane) inputView(c *ui.Context) {
	t := c.Theme()
	running := p.Sess.Running() != nil
	p.wasRunning = running
	// A split can leave the pane barely the divider's minimum height: then
	// the input area trims to just the editor so it stays inside its slot.
	room := p.paneH.Bounds(c).H
	compact := room > 0 && room < 90
	if !compact {
		ui.Divider(c).Background(t.Border.Alpha(0.6))
	}
	pad := [4]float32{8, 12, 12, 12}
	if compact {
		pad = [4]float32{3, 6, 3, 6}
	}
	col := ui.Column(c).FillWidth().Bind(&p.inputColH).Padding(pad[0], pad[1], pad[2], pad[3])
	col = col.PopoverMenu(func(m *ui.Menu) { p.inputMenu(m) })
	col.Children(func() {
		p.inputRect = p.inputColH.Bounds(c)
		if !compact {
			ui.Row(c).Gap(8).PaddingY(3).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Folder).Size(12, 12).TextColor(t.TextMuted)
				ui.Text(c, shortHome(p.Sess.CWD())).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				if gb := p.Sess.GitBranch(); gb != "" {
					ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(t.TextMuted)
					ui.Text(c, gb).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				}
			})
		}
		if running {
			ui.Text(c, i18n.T("terminal.status.in_progress")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
			return
		}
		ui.Box(c).FillWidth().Children(func() {
			iv := editor.View(c, p.ed).FillWidth().Bind(&p.inputH)
			if p.wantInputFocus() {
				iv.Focus()
			}
			if s := p.suggestion(); s != "" {
				p.ghostText(c, s)
			}
		})
	})
}

// inputMenu builds the input-editor context menu:
// edit items, then the pane section.
func (p *Pane) inputMenu(m *ui.Menu) {
	text := p.ed.Buffer.String()
	if sel := p.ed.Selections(); len(sel) > 0 && sel[0].Anchor != sel[0].Head {
		lo, hi := min(sel[0].Anchor, sel[0].Head), max(sel[0].Anchor, sel[0].Head)
		if m.Item(i18n.T("terminal.menu.cut")).Chosen() {
			p.writeClip(text[lo:hi])
			p.ed.Buffer.Edit(editor.Edit{Start: lo, End: hi})
			p.ed.Select(lo, lo)
		}
		if m.Item(i18n.T("terminal.menu.copy")).Chosen() {
			p.writeClip(text[lo:hi])
		}
	} else if text != "" {
		if m.Item(i18n.T("terminal.menu.select_all")).Chosen() {
			p.ed.Select(0, len(text))
		}
	}
	if m.Item(i18n.T("terminal.menu.paste")).Chosen() {
		p.Paste()
	}
	if p.OnBlank != nil {
		m.Separator()
		p.OnBlank(m)
	}
}

// inputMenuExtra is what the editor's own context menu appends after
// its edit items: the pane section.
func (p *Pane) inputMenuExtra(m *ui.Menu) {
	if p.OnBlank != nil {
		m.Separator()
		p.OnBlank(m)
	}
}

// ghostText draws the autosuggestion after the caret (end of input).
func (p *Pane) ghostText(c *ui.Context, s string) {
	t := c.Theme()
	sel := p.ed.Selections()
	caret := 0
	if len(sel) > 0 {
		caret = sel[0].Head
	}
	w, _ := c.MeasureText(1e6, ui.Span{Text: p.ed.Buffer.String()[:caret], Font: p.monoFont(), Size: p.fontSize})
	pad := float32(2) // editor text padding
	ui.Box(c).Absolute().Left(pad + w).Top(pad).Children(func() {
		ui.Text(c, s).Font(p.monoFont()).FontSize(p.fontSize).TextColor(t.TextMuted.Alpha(0.6))
	})
}

func (p *Pane) suggestion() string {
	if !p.autosuggest {
		return ""
	}
	text := p.ed.Buffer.String()
	if text == "" || p.complOpen || p.histOpen || p.searchOpen {
		return ""
	}
	if sel := p.ed.Selections(); len(sel) == 0 || sel[0].Head != len(text) {
		return ""
	}
	if e, ok := p.Hist.Suggest(text); ok && len(e.Command) > len(text) {
		return e.Command[len(text):]
	}
	return ""
}

// --- popups -----------------------------------------------------------------

func (p *Pane) popupView(c *ui.Context) {
	t := c.Theme()
	var items []string
	var idx int
	switch {
	case p.searchOpen:
		items = p.searchItems()
		idx = p.histIdx
		ui.Column(c).FillWidth().Border(1, t.Border).Radius(6).Background(t.Surface).Padding(4).Children(func() {
			ui.TextInput(c, &p.searchQ).Label(i18n.T("terminal.keybinding.history_search")).FillWidth()
			p.menuPanel(c, items, idx, func(i int) {
				p.applyHistory(items[i])
				p.searchOpen = false
			}, false)
		})
	case p.histOpen:
		items = p.histCmds()
		idx = p.histIdx
		p.menuPanel(c, items, idx, func(i int) {
			p.applyHistory(items[i])
			p.histOpen = false
		}, true)
	case p.complOpen && p.compl != nil:
		labels := make([]string, len(p.compl.Items))
		for i, it := range p.compl.Items {
			l := it.Label
			if l == "" {
				l = it.Text
			}
			labels[i] = l
		}
		p.menuPanel(c, labels, p.complIdx, func(i int) {
			p.applyCompletion(i)
		}, true)
	}
}

// menuPanel lists items above the input; border draws a panel frame.
func (p *Pane) menuPanel(c *ui.Context, items []string, idx int, pick func(int), border bool) {
	inner := func() {
		ui.Scroll(c).FillWidth().MaxHeight(210).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for i, s := range items {
					p.menuRow(c, s, i == idx, i, pick)
				}
			})
		})
	}
	if !border {
		inner()
		return
	}
	t := c.Theme()
	ui.Column(c).FillWidth().Border(1, t.Border).Radius(6).Background(t.Surface).Padding(4).MaxHeight(220).Children(inner)
}

func (p *Pane) menuRow(c *ui.Context, s string, sel bool, i int, pick func(int)) {
	t := c.Theme()
	e := ui.Text(c, s).FillWidth().Padding(3, 8).SingleLine().Font(p.monoFont()).FontSize(fonts.Scale(fonts.SizeItem))
	if sel {
		e = e.Background(t.Accent.Alpha(0.3))
	}
	e.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerUp {
			pick(i)
			return true
		}
		return false
	})
}

func (p *Pane) histCmds() []string {
	var out []string
	for _, e := range p.histItems {
		out = append(out, e.Command)
	}
	return out
}

func (p *Pane) searchItems() []string {
	var out []string
	for _, e := range p.Hist.Search(p.searchQ) {
		out = append(out, e.Command)
	}
	return out
}

func (p *Pane) applyHistory(cmd string) {
	p.ed.Buffer.Set(cmd)
	p.ed.Select(len(cmd), len(cmd))
}

func (p *Pane) applyCompletion(i int) {
	if p.compl == nil || i < 0 || i >= len(p.compl.Items) {
		return
	}
	it := p.compl.Items[i]
	text := p.ed.Buffer.String()
	sel := p.ed.Selections()
	caret := len(text)
	if len(sel) > 0 {
		caret = sel[0].Head
	}
	start := p.compl.Start
	p.ed.Buffer.Edit(editor.Edit{Start: start, End: caret, Text: it.Text})
	p.ed.Select(start+len(it.Text), start+len(it.Text))
	p.complSeq++
	p.complOpen = false
}

// --- keys -------------------------------------------------------------------

// complMsg is one completion pipeline stage crossing to the UI thread:
// a debounce tick (scan the buffer now) or a finished result.
type complMsg struct {
	seq    int
	scan   bool
	result complete.Result
}

// maybeComplete schedules the completion menu for the typed text
// (terminal.input.completions_open_while_typing). A goroutine waits out
// the debounce, snapshots the buffer (Buffer.String is goroutine-safe)
// and scans the filesystem; pane state changes only when View drains
// complCh on the UI thread, which drops results whose seq went stale.
func (p *Pane) maybeComplete() {
	if !p.compWhileTyping || p.histOpen || p.searchOpen {
		return
	}
	p.complSeq++
	seq := p.complSeq
	cwd := p.Sess.CWD()
	go func() {
		// Sleep first: OnInput runs before the editor applies typed
		// text, so the buffer is only current after the debounce.
		time.Sleep(120 * time.Millisecond)
		text := p.ed.Buffer.String()
		if text == "" || strings.HasSuffix(text, " ") {
			p.complCh <- complMsg{seq: seq}
			p.invalidate()
			return
		}
		r := complete.Complete(text, len(text), cwd)
		p.complCh <- complMsg{seq: seq, result: *r}
		p.invalidate()
	}()
}

// drainCompletions applies pending completion results on the UI thread.
func (p *Pane) drainCompletions() {
	for {
		select {
		case m := <-p.complCh:
			if m.seq != p.complSeq {
				continue // stale
			}
			if len(m.result.Items) > 1 {
				p.compl, p.complIdx, p.complOpen = &m.result, -1, true
			} else {
				p.complOpen = false
			}
		default:
			return
		}
	}
}

// inputKey intercepts the editor's keys (OnInput).
func (p *Pane) inputKey(ev ui.InputEvent) bool {
	if ev.Kind == ui.InputText {
		p.maybeComplete()
		return false
	}
	if ev.Kind != ui.InputKeyDown {
		return false
	}
	text := p.ed.Buffer.String()
	sel := p.ed.Selections()
	caretAtEnd := len(sel) == 0 || (sel[0].Head == len(text) && sel[0].Anchor == sel[0].Head)

	switch {
	case ev.Key == ui.KeyEnter && ev.Mods == 0:
		if p.complOpen {
			if p.complIdx >= 0 {
				p.applyCompletion(p.complIdx)
				return true
			}
			// Nothing picked: the typed text wins over the menu.
			p.complOpen = false
			p.submit()
			return true
		}
		if p.histOpen || p.searchOpen {
			items := p.histCmds()
			if p.searchOpen {
				items = p.searchItems()
			}
			if p.histIdx < len(items) {
				p.applyHistory(items[p.histIdx])
			}
			p.histOpen, p.searchOpen = false, false
			return true
		}
		p.submit()
		return true
	case ev.Key == ui.KeyEscape:
		if p.complOpen || p.histOpen || p.searchOpen {
			p.complOpen, p.histOpen, p.searchOpen = false, false, false
			return true
		}
		if p.sel != nil {
			p.sel = nil
			return true
		}
	case ev.Key == ui.KeyUp:
		if p.histOpen {
			p.histIdx = max(p.histIdx-1, 0)
			return true
		}
		if p.complOpen {
			if p.complIdx < 0 {
				p.complIdx = len(p.compl.Items) - 1
			} else {
				p.complIdx = (p.complIdx - 1 + len(p.compl.Items)) % len(p.compl.Items)
			}
			return true
		}
		if p.searchOpen {
			p.histIdx = max(p.histIdx-1, 0)
			return true
		}
		if caretOnFirstLine(p.ed) {
			p.openHistory()
			return true
		}
	case ev.Key == ui.KeyDown:
		if p.searchOpen {
			p.histIdx = min(p.histIdx+1, max(len(p.searchItems())-1, 0))
			return true
		}
		if p.histOpen {
			p.histIdx = min(p.histIdx+1, max(len(p.histCmds())-1, 0))
			return true
		}
		if p.complOpen {
			p.complIdx = (p.complIdx + 1) % len(p.compl.Items)
			return true
		}
	case ev.Key == ui.KeyTab:
		if p.complOpen {
			// Tab picks the first item, then cycles — like a shell's
			// menu completion.
			p.complIdx = (p.complIdx + 1) % len(p.compl.Items)
			return true
		}
		p.openCompletion()
		return true
	case ev.Key == ui.KeyRight && ev.Mods == 0:
		if s := p.suggestion(); s != "" && caretAtEnd {
			p.applyHistory(text + s)
			return true
		}
		if p.complOpen && p.complIdx >= 0 {
			p.applyCompletion(p.complIdx)
			return true
		}
	case ev.Key == ui.KeyEnd:
		if s := p.suggestion(); s != "" && caretAtEnd {
			p.applyHistory(text + s)
			return true
		}
	case ev.Key == ui.KeyRight && ev.Mods == ui.Ctrl:
		if s := p.suggestion(); s != "" && caretAtEnd {
			w := strings.TrimRight(s, " ")
			i := strings.IndexAny(w, " ")
			if i > 0 {
				p.applyHistory(text + s[:i+1])
			} else {
				p.applyHistory(text + s)
			}
			return true
		}
	case ev.Key == ui.KeyUp && ev.Mods == ui.Ctrl:
		p.moveSel(-1)
		return true
	case ev.Key == ui.KeyDown && ev.Mods == ui.Ctrl:
		p.moveSel(1)
		return true
	case ev.Key == ui.KeyV && ev.Mods == ui.Ctrl:
		if ev.Repeat {
			return true
		}
		// Rich paste: files and images become quoted paths.
		p.Paste()
		return true
	case ev.Key == ui.KeyC && ev.Mods == ui.Ctrl|ui.Shift:
		if p.sel != nil {
			p.writeClip(p.sel.Output())
		}
		return true
	case ev.Key == ui.KeyR && ev.Mods == ui.Ctrl:
		p.searchOpen = true
		p.searchQ = ""
		p.histIdx = 0
		return true
	case ev.Key == ui.KeyC && ev.Mods == ui.Ctrl:
		if len(sel) > 0 && sel[0].Anchor != sel[0].Head {
			lo, hi := min(sel[0].Anchor, sel[0].Head), max(sel[0].Anchor, sel[0].Head)
			p.writeClip(text[lo:hi])
		} else {
			p.ed.Buffer.Set("")
		}
		return true
	case ev.Key == ui.KeyL && ev.Mods == ui.Ctrl:
		p.Sess.Clear()
		return true
	case ev.Key == ui.KeyK && ev.Mods == ui.Ctrl|ui.Shift:
		p.Sess.Clear()
		return true
	case ev.Key == ui.KeyB && ev.Mods == ui.Ctrl|ui.Shift:
		if p.sel != nil {
			p.toggleBookmark(p.sel)
		}
		return true
	case ev.Key == ui.KeyA && ev.Mods == ui.Ctrl|ui.Shift:
		p.selectAllBlocks()
		return true
	case ev.Key == ui.KeyUp && ev.Mods == ui.Shift:
		p.expandSel(-1)
		return true
	case ev.Key == ui.KeyDown && ev.Mods == ui.Shift:
		p.expandSel(1)
		return true
	case ev.Key == ui.KeyUp && ev.Mods == ui.Ctrl|ui.Shift:
		if p.sel != nil {
			p.scrollToBlock(p.sel, false)
		}
		return true
	case ev.Key == ui.KeyDown && ev.Mods == ui.Ctrl|ui.Shift:
		if p.sel != nil {
			p.scrollToBlock(p.sel, true)
		}
		return true
	case ev.Key == ui.KeyF && ev.Mods == ui.Ctrl|ui.Shift:
		p.openFind(p.sel)
		return true
	case ev.Key == ui.KeyUp && ev.Mods == ui.Alt:
		p.bookmarkNav(-1)
		return true
	case ev.Key == ui.KeyDown && ev.Mods == ui.Alt:
		p.bookmarkNav(1)
		return true
	case ev.Key == ui.KeyPageUp:
		p.scrollBy(-p.listH.Bounds(nil).H)
		return true
	case ev.Key == ui.KeyPageDown:
		p.scrollBy(p.listH.Bounds(nil).H)
		return true
	case ev.Key == ui.KeyUp && ev.Mods == ui.Alt|ui.Shift:
		p.scrollBy(-p.cellH)
		return true
	case ev.Key == ui.KeyDown && ev.Mods == ui.Alt|ui.Shift:
		p.scrollBy(p.cellH)
		return true
	}
	return false
}

// Paste puts the clipboard into the input editor — or, on a bare
// session, pastes it into the program: file paths or a materialized
// file/image when the clipboard has them, text otherwise.
func (p *Pane) Paste() {
	if p.Sess.Bare() {
		t := p.Sess.InitTerm()
		if t == nil {
			return
		}
		paths, files := clipRead()
		if len(paths)+len(files) > 0 {
			p.dispatchRichPaste(paths, files, p.Sess.PasteDest, t.Paste)
			return
		}
		p.svcMu.Lock()
		svc := p.svc
		p.svcMu.Unlock()
		if svc != (ui.Services{}) {
			if text := c_readClip(svc); text != "" {
				t.Paste(text)
			}
		}
		return
	}
	if text, ok := p.clipboardPayload(); ok && text != "" {
		p.insertInput(text)
		return
	}
	p.svcMu.Lock()
	svc := p.svc
	p.svcMu.Unlock()
	if svc == (ui.Services{}) {
		return
	}
	if text := c_readClip(svc); text != "" {
		p.insertInput(text)
	}
}

func c_readClip(svc ui.Services) string { return svc.ReadClipboard() }

func (p *Pane) writeClip(s string) {
	p.svcMu.Lock()
	svc := p.svc
	p.svcMu.Unlock()
	if svc != (ui.Services{}) {
		svc.WriteClipboard(s)
	}
}

// moveSel shifts the block selection by d, or selects the last block
// when none is.
func (p *Pane) moveSel(d int) {
	bs := p.Sess.Blocks()
	if len(bs) == 0 {
		return
	}
	i := len(bs) - 1
	if p.sel != nil {
		for j, b := range bs {
			if b == p.sel {
				i = j + d
				break
			}
		}
		i = max(0, min(i, len(bs)-1))
	}
	p.sel = bs[i]
}

// caretOnFirstLine reports whether the caret is on the buffer's first line.
func caretOnFirstLine(ed *editor.State) bool {
	sel := ed.Selections()
	if len(sel) == 0 {
		return true
	}
	return strings.LastIndexByte(ed.Buffer.String()[:sel[0].Head], '\n') < 0
}

func (p *Pane) openHistory() {
	p.histItems = p.Hist.Search("")
	p.histIdx = 0
	p.histOpen = len(p.histItems) > 0
}

func (p *Pane) openCompletion() {
	p.complSeq++
	text := p.ed.Buffer.String()
	caret := len(text)
	if sel := p.ed.Selections(); len(sel) > 0 {
		caret = sel[0].Head
	}
	p.compl = complete.Complete(text, caret, p.Sess.CWD())
	if len(p.compl.Items) == 1 {
		p.applyCompletion(0)
		return
	}
	p.complOpen = len(p.compl.Items) > 0
	p.complIdx = 0
}

// submit runs the input, records history and scrolls to the bottom.
func (p *Pane) submit() {
	cmd := strings.TrimRight(p.ed.Buffer.String(), "\n")
	if strings.TrimSpace(cmd) == "" {
		return
	}
	p.ed.Buffer.Set("")
	p.ed.Select(0, 0)
	p.needSnapBottom = true
	p.scroll.Y = p.scroll.MaxY
	if b := p.Sess.Submit(cmd); b != nil && p.OnSubmit != nil {
		p.OnSubmit(cmd)
	}
}

// helpers --------------------------------------------------------------------

func hasOutput(b *session.Block) bool {
	return b.DisplayRows() > 0 || b.Running()
}

func shortHome(d string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return displayPath(d)
	}
	if d == home {
		return "~"
	}
	if strings.HasPrefix(d, home+"/") || strings.HasPrefix(d, home+`\`) {
		return "~" + d[len(home):]
	}
	return displayPath(d)
}

// displayPath renders a drive-letter path with Windows separators;
// POSIX paths (Git Bash, WSL panes) display as-is.
func displayPath(d string) string {
	if len(d) >= 3 && d[1] == ':' && d[2] == '/' &&
		(d[0] >= 'A' && d[0] <= 'Z' || d[0] >= 'a' && d[0] <= 'z') {
		return strings.ReplaceAll(d, "/", `\`)
	}
	return d
}

func fmtDur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

// --- workspace integration -------------------------------------------------

// CWD is the pane's working directory.
// FontSizeNow is the pane's live terminal/input font size.
func (p *Pane) FontSizeNow() float32 { return p.fontSize }

// InputRect is the last committed bounds of the input editor's area
// (the prompt row plus the editor), in window DIPs; zero before render.
func (p *Pane) InputRect() ui.Rect { return p.inputRect }

// InputText is the input editor's current content (tests).
func (p *Pane) InputText() string { return p.ed.Buffer.String() }

// ComplOpenNow reports the while-typing completion menu's state (tests).
func (p *Pane) ComplOpenNow() bool { return p.complOpen }

func (p *Pane) CWD() string { return p.Sess.CWD() }

// Title is the tab title for the pane: the running command while one
// runs, else the working directory (Warp's rule, abbreviated).
func (p *Pane) Title() string {
	if r := p.Sess.Running(); r != nil && r.Command != "" {
		return r.Command
	}
	if d := p.Sess.CWD(); d != "" {
		return shortHome(d)
	}
	return "Shell"
}

// Close ends the pane's session.
func (p *Pane) Close() { p.Sess.Close() }

// Exited reports the shell ended.
func (p *Pane) Exited() bool { return p.Sess.Exited() }

// OnExit registers a callback fired when the shell ends; the workspace
// closes the pane on it.
func (p *Pane) OnExit(fn func()) { p.Sess.SetOnExit(fn) }

// Focus gives the pane the keyboard focus (its find bar, copy mode, running
// terminal, or block-mode input editor).
func (p *Pane) Focus() {
	if p.findOpen {
		p.findInputH.Focus()
		return
	}
	if p.InCopyMode() {
		if p.copyMode.searching {
			p.copyMode.searchH.Focus()
		} else {
			p.copyModeH.Focus()
		}
		return
	}
	if p.Sess != nil && p.Sess.Bare() {
		p.runH.Focus()
		return
	}
	if r := p.Sess.Running(); r != nil && r.Term != nil {
		p.runH.Focus()
		return
	}
	p.inputH.Focus()
}

// ResetInput clears leaked mouse reporting, focus events, alternate screen and
// keyboard modes left behind after a child TUI crashes or exits abnormally.
func (p *Pane) ResetInput() {
	if p == nil || p.Sess == nil {
		return
	}
	p.Sess.ResetInput()
}

// Dimmed overlays the pane with the foreground at 10% opacity, Warp's
// inactive-pane dim (fg_overlay_2), drawn by the workspace wrapper.
// SetDim records whether the pane renders the inactive overlay; the
// workspace sets it from its focused pane each frame.
func (p *Pane) SetDim(d bool) { p.dim = d }

// SetFocused marks whether the workspace routes the keyboard here; the
// input only hard-focuses while focused, or split panes would steal it
// from each other. New panes start focused (single-pane workspaces).
func (p *Pane) SetFocused(f bool) { p.wfocus = f }

// wantInputFocus reports whether the pane auto-focuses its input every
// frame: when the workspace doesn't drive focus (wfocus unset means
// single-pane use, always focused) or while it does.
func (p *Pane) wantInputFocus() bool { return p.wfocus }

// RunningCommands reports how many of the pane's blocks still run
// (close-confirm counts them, as Warp's quit_warning does).
func (p *Pane) RunningCommands() int {
	n := 0
	for _, b := range p.Sess.Blocks() {
		if b.Running() {
			n++
		}
	}
	return n
}
