package editorpane

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/lsp"
	"gotta/internal/theme"
)

// paneMockLSP is an in-process LSP 3.17 server over lsp.NewPipePair() for
// deterministic testing of editorpane's LSP bridge.
type paneMockLSP struct {
	conn *lsp.Conn

	mu                sync.Mutex
	supportsPullDiags bool
	prepareRenameOK   bool
	prepareRenameErr  string
	docs              map[string]string
	openedURIs        []string
	changedURIs       []string
	savedURIs         []string
	closedURIs        []string
	executedCmds      []string
	pullCount         int
	defLocationLinks  bool

	completionItems []lsp.CompletionItem
	hoverMarkdown   string
	defLocations    []lsp.Location
	defLinks        []lsp.LocationLink
	typeDefLocs     []lsp.Location
	implLocs        []lsp.Location
	refLocations    []lsp.Location
	symbols         []lsp.DocumentSymbol
	inlayHints      []lsp.InlayHint
	pullDiags       []lsp.Diagnostic
	codeActions     []lsp.CodeAction
	formatEdits     []lsp.TextEdit
	renameEdit      *lsp.WorkspaceEdit
	sigHelp         *lsp.SignatureHelp
}

func newPaneMockLSP(srvEnd io.ReadWriteCloser) *paneMockLSP {
	m := &paneMockLSP{
		prepareRenameOK: true,
		docs:            make(map[string]string),
	}
	m.conn = lsp.NewConn(srvEnd, lsp.RPCHandlerFuncs{
		OnRequest:      m.handleRequest,
		OnNotification: m.handleNotification,
	})
	m.conn.Start()
	return m
}

func (m *paneMockLSP) Close() {
	_ = m.conn.Close()
}

func (m *paneMockLSP) publishDiagnostics(uri string, diags []lsp.Diagnostic) {
	_ = m.conn.Notify("textDocument/publishDiagnostics", lsp.PublishDiagnosticsParams{
		URI:         uri,
		Diagnostics: diags,
	})
}

func (m *paneMockLSP) handleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	switch method {
	case "initialize":
		caps := lsp.ServerCapabilities{
			PositionEncoding: "utf-16",
			TextDocumentSync: &lsp.TextDocumentSyncOptions{
				OpenClose: true,
				Change:    lsp.SyncFull,
				Save:      &lsp.SaveOptions{IncludeText: true},
			},
			CompletionProvider: &lsp.CompletionOptions{
				TriggerCharacters: []string{".", ":", ">"},
			},
			HoverProvider:              lsp.CapabilityFlag{Enabled: true},
			SignatureHelpProvider:      &lsp.SignatureHelpOptions{TriggerCharacters: []string{"(", ","}},
			DefinitionProvider:         lsp.CapabilityFlag{Enabled: true},
			TypeDefinitionProvider:     lsp.CapabilityFlag{Enabled: true},
			ImplementationProvider:     lsp.CapabilityFlag{Enabled: true},
			ReferencesProvider:         lsp.CapabilityFlag{Enabled: true},
			DocumentSymbolProvider:     lsp.CapabilityFlag{Enabled: true},
			CodeActionProvider:         lsp.CapabilityFlag{Enabled: true},
			DocumentFormattingProvider: lsp.CapabilityFlag{Enabled: true},
			RenameProvider:             lsp.RenameOptions{Enabled: true, PrepareProvider: true},
			InlayHintProvider:          lsp.CapabilityFlag{Enabled: true},
		}
		if m.supportsPullDiags {
			caps.DiagnosticProvider = &lsp.DiagnosticOptions{Identifier: "roslyn-mock"}
		}
		return lsp.InitializeResult{
			ServerInfo:   &lsp.ServerInfo{Name: "mock-lsp", Version: "1.0"},
			Capabilities: caps,
		}, nil

	case "shutdown":
		return nil, nil

	case "textDocument/completion":
		return lsp.CompletionList{Items: append([]lsp.CompletionItem(nil), m.completionItems...)}, nil

	case "textDocument/hover":
		if m.hoverMarkdown == "" {
			return nil, nil
		}
		return &lsp.Hover{
			Contents: lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: m.hoverMarkdown},
		}, nil

	case "textDocument/definition":
		if m.defLocationLinks && len(m.defLinks) > 0 {
			return m.defLinks, nil
		}
		return m.defLocations, nil

	case "textDocument/typeDefinition":
		return m.typeDefLocs, nil

	case "textDocument/implementation":
		return m.implLocs, nil

	case "textDocument/references":
		return m.refLocations, nil

	case "textDocument/documentSymbol":
		return m.symbols, nil

	case "textDocument/inlayHint":
		return m.inlayHints, nil

	case "textDocument/diagnostic":
		m.pullCount++
		return lsp.DocumentDiagnosticReport{
			Kind:     lsp.DiagnosticReportFull,
			ResultID: "pull-1",
			Items:    append([]lsp.Diagnostic(nil), m.pullDiags...),
		}, nil

	case "textDocument/prepareRename":
		if m.prepareRenameErr != "" {
			return nil, &lsp.RPCError{Code: lsp.ErrCodeInvalidRequest, Message: m.prepareRenameErr}
		}
		if !m.prepareRenameOK {
			return nil, nil
		}
		return lsp.PrepareRenameResult{
			Range:       lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 10}},
			Placeholder: "hello",
		}, nil

	case "textDocument/rename":
		return m.renameEdit, nil

	case "textDocument/codeAction":
		return m.codeActions, nil

	case "workspace/executeCommand":
		var p lsp.ExecuteCommandParams
		_ = json.Unmarshal(params, &p)
		m.executedCmds = append(m.executedCmds, p.Command)
		return map[string]any{"ok": true}, nil

	case "textDocument/formatting":
		return m.formatEdits, nil

	case "textDocument/signatureHelp":
		return m.sigHelp, nil
	}
	return nil, nil
}

func (m *paneMockLSP) handleNotification(method string, params json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()

	switch method {
	case "textDocument/didOpen":
		var p lsp.DidOpenTextDocumentParams
		_ = json.Unmarshal(params, &p)
		m.docs[lsp.NormalizeURI(p.TextDocument.URI)] = p.TextDocument.Text
		m.openedURIs = append(m.openedURIs, p.TextDocument.URI)
	case "textDocument/didChange":
		var p lsp.DidChangeTextDocumentParams
		_ = json.Unmarshal(params, &p)
		if len(p.ContentChanges) > 0 {
			m.docs[lsp.NormalizeURI(p.TextDocument.URI)] = p.ContentChanges[len(p.ContentChanges)-1].Text
		}
		m.changedURIs = append(m.changedURIs, p.TextDocument.URI)
	case "textDocument/didSave":
		var p lsp.DidSaveTextDocumentParams
		_ = json.Unmarshal(params, &p)
		m.savedURIs = append(m.savedURIs, p.TextDocument.URI)
	case "textDocument/didClose":
		var p lsp.DidCloseTextDocumentParams
		_ = json.Unmarshal(params, &p)
		m.closedURIs = append(m.closedURIs, p.TextDocument.URI)
	}
}

func newTestLSPManager(t *testing.T, configure func(srv *paneMockLSP)) (*lsp.Manager, func() *paneMockLSP, *atomic.Int32) {
	t.Helper()
	var (
		mu      sync.Mutex
		latest  *paneMockLSP
		allSrvs []*paneMockLSP
		starts  atomic.Int32
	)
	mgr := lsp.NewManager(lsp.ManagerOptions{
		Registry: lsp.DefaultRegistry(),
		DetectFunc: func(spec lsp.ServerSpec, rootPath string) lsp.DetectedServer {
			return lsp.DetectedServer{
				Spec:    spec,
				Found:   true,
				Command: spec.ID + "-mock",
			}
		},
		TransportFactory: lsp.TransportFactoryFunc(func(ctx context.Context, cfg lsp.LaunchConfig) (lsp.Transport, error) {
			starts.Add(1)
			cEnd, sEnd := lsp.NewPipePair()
			srv := newPaneMockLSP(sEnd)
			if configure != nil {
				configure(srv)
			}
			mu.Lock()
			latest = srv
			allSrvs = append(allSrvs, srv)
			mu.Unlock()
			return lsp.NewStreamTransport(cEnd, nil), nil
		}),
	})
	t.Cleanup(func() {
		_ = mgr.StopAll(context.Background())
		mu.Lock()
		for _, s := range allSrvs {
			s.Close()
		}
		mu.Unlock()
	})
	getSrv := func() *paneMockLSP {
		mu.Lock()
		defer mu.Unlock()
		return latest
	}
	return mgr, getSrv, &starts
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func TestLSPBridge_CompletionSnippetFallbackHoverAndAdditionalEdits(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n"), 0o644)
	goFile := filepath.Join(dir, "main.go")
	src := "package main\n\nfunc main() {\n\tfmt.\n}\n"
	_ = os.WriteFile(goFile, []byte(src), 0o644)

	mgr, getSrv, _ := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.completionItems = []lsp.CompletionItem{
			{
				Label:            "Println",
				Detail:           "func(a ...any) (n int, err error)",
				Kind:             lsp.CompletionKindFunction,
				InsertText:       "Println(${1:msg})$0",
				InsertTextFormat: lsp.InsertTextFormatSnippet,
				Documentation:    lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: "Prints **formatted** output."},
				AdditionalTextEdits: []lsp.TextEdit{
					{
						Range:   lsp.Range{Start: lsp.Position{Line: 1, Character: 0}, End: lsp.Position{Line: 1, Character: 0}},
						NewText: "import \"fmt\"\n",
					},
				},
			},
			{
				Label:            "BadSnippet",
				Kind:             lsp.CompletionKindSnippet,
				InsertText:       "bad(${1|one,two|})", // choice syntax unsupported by editor.ParseSnippet -> must fallback safely!
				InsertTextFormat: lsp.InsertTextFormatSnippet,
			},
		}
		srv.hoverMarkdown = "```go\nfunc Println(a ...any) (int, error)\n```\n---\nWrites to [stdout](https://pkg.go.dev/fmt)."
	})

	ep := New(theme.Dark)
	ep.lspChangeDebounce = 25 * time.Millisecond
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(goFile, 4, 6); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return getSrv() != nil
	}, "mock LSP server startup")

	// Unit-verify completion conversion: snippet parsing + safe fallback on unsupported choice snippet.
	compStart, edItems := convertCompletionItems(src, 33, 33, getSrv().completionItems)
	if compStart != 33 || len(edItems) != 2 {
		t.Fatalf("convertCompletionItems start=%d len=%d", compStart, len(edItems))
	}
	if edItems[0].Snippet == nil || edItems[0].Snippet.Text() != "Println(msg)" {
		t.Fatalf("expected valid snippet Println(msg), got %+v", edItems[0])
	}
	if edItems[0].Kind != editor.CompletionFunction {
		t.Fatalf("expected CompletionFunction, got %v", edItems[0].Kind)
	}
	if edItems[1].Snippet != nil || edItems[1].Insert != "bad(${1|one,two|})" {
		t.Fatalf("expected safe plain Insert fallback on snippet error, got snippet=%v insert=%q", edItems[1].Snippet, edItems[1].Insert)
	}

	// Trigger live OnCompletion via State callback and verify ShowCompletions renders label.
	f := ep.Active()
	dotOff := strings.Index(src, "fmt.") + len("fmt.")
	f.St.Select(dotOff, dotOff)
	f.St.Run(editor.ShowCompletions)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return tt.HasText("Println")
	}, "completion popup showing Println")

	// Simulate accepting Println and verify AdditionalTextEdits auto-import is applied cleanly!
	f.Buf.Edit(editor.Edit{Start: dotOff, End: dotOff, Text: "Println(msg)"})
	tt.Frame()
	if !strings.Contains(f.Buf.String(), `import "fmt"`) {
		t.Fatalf("AdditionalTextEdits auto-import not applied; buf=%q", f.Buf.String())
	}

	// Trigger Hover via State.Run(editor.ShowHover) and verify formatted hover card renders!
	f.St.Run(editor.ShowHover)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		for _, txt := range tt.Texts() {
			if strings.Contains(txt, "func Println") && strings.Contains(txt, "Writes to stdout.") {
				return true
			}
		}
		return false
	}, "formatted hover text rendered")
}

func TestLSPBridge_PushAndPullDiagnosticsAndNavigation(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "App.csproj"), []byte("<Project/>"), 0o644)
	csFile := filepath.Join(dir, "Program.cs")
	// Include emoji & CJK on line 1 to verify UTF-16 <-> UTF-8 byte offset conversion!
	src := "using System;\n// 🚀中文\nclass Program {\n  void Run() { var x = unknownVar; }\n}\n"
	_ = os.WriteFile(csFile, []byte(src), 0o644)
	uri := lsp.PathToURI(csFile)

	mgr, getSrv, _ := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.supportsPullDiags = true
		srv.pullDiags = []lsp.Diagnostic{
			{
				Range:    lsp.Range{Start: lsp.Position{Line: 3, Character: 23}, End: lsp.Position{Line: 3, Character: 33}},
				Severity: lsp.SeverityError,
				Code:     "CS0103",
				Source:   "roslyn",
				Message:  "The name 'unknownVar' does not exist",
			},
			{
				Range:    lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 13}},
				Severity: lsp.SeverityWarning,
				Code:     "CS8019",
				Source:   "roslyn",
				Message:  "Unnecessary using directive",
			},
		}
	})

	ep := New(theme.Dark)
	ep.lspChangeDebounce = 25 * time.Millisecond
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(csFile, 1, 1); err != nil {
		t.Fatal(err)
	}
	if l := ep.Active().Buf.Language(); l == nil || l.Name != "C#" {
		t.Fatalf("expected C# language, got %v", l)
	}

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return len(ep.Active().St.Diagnostics()) == 2
	}, "pull diagnostics populated on C# file")

	// Verify NextDiagnostic / PrevDiagnostic jump between line 0 and line 3 (and wrap).
	ep.Active().St.GoTo(editor.Pos{Line: 0, Col: 0})
	ep.NextDiagnostic()
	if got := ep.Active().St.CursorPos().Line; got != 3 {
		t.Fatalf("NextDiagnostic line = %d, want 3", got)
	}
	ep.NextDiagnostic() // wraps back to line 0
	if got := ep.Active().St.CursorPos().Line; got != 0 {
		t.Fatalf("NextDiagnostic wrap line = %d, want 0", got)
	}
	ep.PrevDiagnostic() // wraps to line 3
	if got := ep.Active().St.CursorPos().Line; got != 3 {
		t.Fatalf("PrevDiagnostic wrap line = %d, want 3", got)
	}

	// Also verify push diagnostics override via textDocument/publishDiagnostics with UTF-16 offset on emoji line!
	getSrv().publishDiagnostics(uri, []lsp.Diagnostic{
		{
			Range:    lsp.Range{Start: lsp.Position{Line: 1, Character: 5}, End: lsp.Position{Line: 1, Character: 7}},
			Severity: lsp.SeverityWarning,
			Source:   "analyzer",
			Message:  "comment note",
		},
	})
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		ds := ep.Active().St.Diagnostics()
		return len(ds) == 1 && strings.Contains(ds[0].Message, "comment note")
	}, "push diagnostic received on UI thread")

	d := ep.Active().St.Diagnostics()[0]
	gotSlice := ep.Active().Buf.Slice(d.Start, d.End)
	if gotSlice != "中文" {
		t.Fatalf("UTF-16 range converted to slice %q, want %q", gotSlice, "中文")
	}
}

func TestLSPBridge_GotoDefinitionLocationLinkTypeDefImplAndReferences(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/nav\n"), 0o644)
	mainFile := filepath.Join(dir, "main.go")
	libFile := filepath.Join(dir, "lib.go")
	_ = os.WriteFile(mainFile, []byte("package main\n\nfunc main() { helper() }\n"), 0o644)
	_ = os.WriteFile(libFile, []byte("package main\n\ntype Runner interface{}\nfunc helper() {}\n"), 0o644)

	mgr, getSrv, _ := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.defLocationLinks = true
		srv.defLinks = []lsp.LocationLink{
			{
				TargetURI:            lsp.PathToURI(libFile),
				TargetRange:          lsp.Range{Start: lsp.Position{Line: 3, Character: 0}, End: lsp.Position{Line: 3, Character: 16}},
				TargetSelectionRange: lsp.Range{Start: lsp.Position{Line: 3, Character: 5}, End: lsp.Position{Line: 3, Character: 11}},
			},
		}
		srv.typeDefLocs = []lsp.Location{
			{URI: lsp.PathToURI(libFile), Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 11}}},
		}
		srv.implLocs = []lsp.Location{
			{URI: lsp.PathToURI(mainFile), Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 14}, End: lsp.Position{Line: 2, Character: 20}}},
			{URI: lsp.PathToURI(libFile), Range: lsp.Range{Start: lsp.Position{Line: 3, Character: 5}, End: lsp.Position{Line: 3, Character: 11}}},
		}
		srv.refLocations = []lsp.Location{
			{URI: lsp.PathToURI(mainFile), Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 14}, End: lsp.Position{Line: 2, Character: 20}}},
			{URI: lsp.PathToURI(libFile), Range: lsp.Range{Start: lsp.Position{Line: 3, Character: 5}, End: lsp.Position{Line: 3, Character: 11}}},
		}
	})

	ep := New(theme.Dark)
	ep.SetLSPManager(mgr)
	defer ep.Close()

	var jumpedPath string
	var jumpedLine, jumpedCol int
	ep.SetOnOpenLocation(func(path string, line, col int) {
		jumpedPath, jumpedLine, jumpedCol = path, line, col
	})

	if err := ep.OpenFile(mainFile, 3, 16); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return getSrv() != nil
	}, "server ready")

	// GotoDefinition via LocationLink calls onOpenLocation with 1-based line 4, col 6.
	ep.GotoDefinition()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return jumpedPath != ""
	}, "GotoDefinition callback fired")
	if lsp.NormalizePath(jumpedPath) != lsp.NormalizePath(libFile) || jumpedLine != 4 || jumpedCol != 6 {
		t.Fatalf("GotoDefinition jumped to %s:%d:%d, want %s:4:6", jumpedPath, jumpedLine, jumpedCol, libFile)
	}

	// GotoTypeDefinition.
	jumpedPath = ""
	ep.GotoTypeDefinition()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return jumpedPath != ""
	}, "GotoTypeDefinition callback fired")
	if jumpedLine != 3 || jumpedCol != 6 {
		t.Fatalf("GotoTypeDefinition jumped to %d:%d, want 3:6", jumpedLine, jumpedCol)
	}

	// GotoImplementation (multi-target -> jumps + opens References dock!).
	ep.GotoImplementation()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.dockOpen && ep.dockTab == dockReferences && len(ep.refs) == 2
	}, "GotoImplementation populated references dock")

	// FindReferences populates previews for both open main.go and closed lib.go!
	ep.dockOpen = false
	ep.refs = nil
	ep.FindReferences()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.dockOpen && ep.dockTab == dockReferences && len(ep.refs) == 2
	}, "FindReferences populated refs")
	if !strings.Contains(ep.refs[1].Preview, "func helper()") {
		t.Fatalf("closed file preview = %q, want func helper()", ep.refs[1].Preview)
	}
	if len(ep.Active().St.TextBackgrounds) == 0 {
		t.Fatal("expected in-file reference highlights on TextBackgrounds")
	}

	// With onOpenLocation == nil, GotoDefinition opens lib.go directly in-pane!
	ep.SetOnOpenLocation(nil)
	ep.GotoDefinition()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.Active() != nil && lsp.NormalizePath(ep.Active().Path) == lsp.NormalizePath(libFile)
	}, "GotoDefinition opened lib.go in-pane")
	if pos := ep.Active().St.CursorPos(); pos.Line != 3 || pos.Col != 5 {
		t.Fatalf("in-pane GotoDefinition pos = %+v, want Line:3 Col:5", pos)
	}
}

func TestLSPBridge_CrossFileRenameAndCodeActionAndFormat(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/refactor\n"), 0o644)
	openFile := filepath.Join(dir, "main.go")
	closedFile := filepath.Join(dir, "other.go")
	_ = os.WriteFile(openFile, []byte("package main\n\nfunc hello() {}\n"), 0o644)
	_ = os.WriteFile(closedFile, []byte("package main\n\nfunc use() { hello() }\n"), 0o644)

	mgr, getSrv, _ := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.renameEdit = &lsp.WorkspaceEdit{
			Changes: map[lsp.DocumentURI][]lsp.TextEdit{
				lsp.PathToURI(openFile): {
					{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 10}}, NewText: "greet"},
				},
				lsp.PathToURI(closedFile): {
					{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 13}, End: lsp.Position{Line: 2, Character: 18}}, NewText: "greet"},
				},
			},
		}
		srv.codeActions = []lsp.CodeAction{
			{
				Title:       "Add doc comment",
				Kind:        lsp.CodeActionQuickFix,
				IsPreferred: true,
				Edit: &lsp.WorkspaceEdit{
					Changes: map[lsp.DocumentURI][]lsp.TextEdit{
						lsp.PathToURI(openFile): {
							{Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 2, Character: 0}}, NewText: "// greet says hi.\n"},
						},
					},
				},
				Command: &lsp.Command{Title: "Log fix", Command: "mock.logFix", Arguments: []any{"greet"}},
			},
		}
		srv.formatEdits = []lsp.TextEdit{
			{Range: lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 4, Character: 0}}, NewText: "package main\n\n// greet says hi.\nfunc greet() {\n}\n"},
		}
	})

	ep := New(theme.Dark)
	ep.lspChangeDebounce = 25 * time.Millisecond
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(openFile, 3, 7); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return getSrv() != nil
	}, "server ready")

	// 1. Multi-file Rename: PrepareRename -> inline bar -> commit -> edits open buffer (undoable!) AND closed file on disk!
	ep.StartRename()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.renameOpen && ep.renameText == "hello"
	}, "inline rename bar opened with PrepareRename placeholder")

	ep.renameText = "greet"
	ep.commitRename()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return !ep.renameOpen && strings.Contains(ep.Active().Buf.String(), "func greet()")
	}, "open buffer renamed")

	diskBytes, err := os.ReadFile(closedFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(diskBytes), "greet()") {
		t.Fatalf("closed file not updated on disk: %q", string(diskBytes))
	}
	// Confirm open buffer edit used f.Buf.Edit (undoable!).
	if !ep.Active().Buf.CanUndo() {
		t.Fatal("rename edit on open buffer must be undoable")
	}

	// 2. Code Actions: query -> execute -> applies WorkspaceEdit + ExecuteCommand!
	ep.OpenCodeActions()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.codeActionsOpen && !ep.codeActionsLoading && len(ep.codeActions) == 1
	}, "code actions loaded")

	ep.executeCodeAction(0)
	if !strings.Contains(ep.Active().Buf.String(), "// greet says hi.") {
		t.Fatalf("code action edit not applied: %q", ep.Active().Buf.String())
	}
	waitUntil(t, 3*time.Second, func() bool {
		srv := getSrv()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.executedCmds) == 1 && srv.executedCmds[0] == "mock.logFix"
	}, "code action ExecuteCommand invoked")

	// 3. LSP FormatDocument + FormatOnSave + didSave notification!
	ep.FormatDocument()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return strings.Contains(ep.Active().Buf.String(), "func greet() {\n}")
	}, "LSP FormatDocument applied")

	ep.SetLSPConfig(true, true, true)
	ep.Active().Buf.Set("package main\n\n// greet says hi.\nfunc greet() {}\n")
	if err := ep.Save(); err != nil {
		t.Fatal(err)
	}
	savedDisk, _ := os.ReadFile(openFile)
	if !strings.Contains(string(savedDisk), "func greet() {\n}") {
		t.Fatalf("formatOnSave did not format before save: %q", string(savedDisk))
	}
	waitUntil(t, 3*time.Second, func() bool {
		srv := getSrv()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.savedURIs) > 0
	}, "didSave sent to LSP server")
}

func TestLSPBridge_InlaysSymbolsDebounceReloadSignatureHelpAndRestart(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]\nname = \"demo\"\n"), 0o644)
	rsFile := filepath.Join(dir, "main.rs")
	_ = os.WriteFile(rsFile, []byte("fn add(a: i32, b: i32) -> i32 {\n    let x = a + b;\n    x\n}\n"), 0o644)

	mgr, getSrv, starts := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.symbols = []lsp.DocumentSymbol{
			{
				Name:           "add",
				Detail:         "fn(i32, i32) -> i32",
				Kind:           lsp.SymbolFunction,
				Range:          lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 3, Character: 1}},
				SelectionRange: lsp.Range{Start: lsp.Position{Line: 0, Character: 3}, End: lsp.Position{Line: 0, Character: 6}},
			},
		}
		srv.inlayHints = []lsp.InlayHint{
			{Position: lsp.Position{Line: 1, Character: 9}, Label: ": i32", Kind: lsp.InlayHintType},
		}
		srv.sigHelp = &lsp.SignatureHelp{
			ActiveSignature: 0,
			ActiveParameter: 1,
			Signatures: []lsp.SignatureInformation{
				{
					Label: "fn add(a: i32, b: i32) -> i32",
					Parameters: []lsp.ParameterInformation{
						{Label: "a: i32"},
						{Label: "b: i32", Documentation: "second operand"},
					},
				},
			},
		}
	})

	ep := New(theme.Dark)
	ep.lspChangeDebounce = 25 * time.Millisecond
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(rsFile, 2, 5); err != nil {
		t.Fatal(err)
	}
	if l := ep.Active().Buf.Language(); l == nil || l.Name != "Rust" {
		t.Fatalf("expected Rust language, got %v", l)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)

	// Wait for DocumentSymbols + InlayHints fetched after didOpen.
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		f := ep.Active()
		return len(f.symbols) == 1 && len(f.inlayHints) == 1
	}, "symbols and inlay hints loaded")

	// ToggleInlayHints disables & re-enables inlay hints.
	ep.ToggleInlayHints()
	if ep.lspInlayHints || len(ep.Active().inlayHints) != 0 {
		t.Fatal("ToggleInlayHints did not clear inlay hints")
	}
	ep.ToggleInlayHints()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return len(ep.Active().inlayHints) == 1
	}, "inlay hints restored on toggle")

	// Buffer edit triggers debounced didChange!
	ep.Active().Buf.Set("fn add(a: i32, b: i32) -> i32 {\n    let x = a + b + 1;\n    x\n}\n")
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		srv := getSrv()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.changedURIs) > 0 && strings.Contains(srv.docs[lsp.NormalizeURI(lsp.PathToURI(rsFile))], "a + b + 1")
	}, "debounced didChange delivered")

	// External reload fix (#90): uses f.Buf.Reset, preserves St & LSP hooks, notifies LSP didChange!
	ep.Active().Buf.MarkSaved()
	oldSt := ep.Active().St
	time.Sleep(20 * time.Millisecond)
	_ = os.WriteFile(rsFile, []byte("fn add(a: i32, b: i32) -> i32 {\n    a + b + 2\n}\n"), 0o644)
	ep.pollWatches()
	if ep.Active().St != oldSt || ep.Active().St.OnCompletion == nil || ep.Active().St.OnHover == nil || ep.Active().St.OnDefinition == nil {
		t.Fatal("reload replaced St or lost LSP hooks")
	}
	waitUntil(t, 3*time.Second, func() bool {
		srv := getSrv()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return strings.Contains(srv.docs[lsp.NormalizeURI(lsp.PathToURI(rsFile))], "a + b + 2")
	}, "reload synced updated text to LSP")

	// Signature help triggers on '(' and dismisses on ')'!
	ep.handleEditorInput(ep.Active(), ui.InputEvent{Kind: ui.InputText, Text: "("})
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return ep.sigHelp != nil && tt.HasText("second operand")
	}, "signature help strip displayed")
	ep.handleEditorInput(ep.Active(), ui.InputEvent{Kind: ui.InputText, Text: ")"})
	tt.Frame()
	if ep.sigHelp != nil {
		t.Fatal("signature help did not dismiss on ')'")
	}

	// RestartLSP spawns a fresh server instance!
	beforeStarts := starts.Load()
	ep.RestartLSP()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return starts.Load() > beforeStarts
	}, "RestartLSP spawned a fresh server")

	// CloseTab emits textDocument/didClose!
	srvAfterRestart := getSrv()
	ep.CloseTab(0)
	waitUntil(t, 3*time.Second, func() bool {
		srvAfterRestart.mu.Lock()
		defer srvAfterRestart.mu.Unlock()
		return len(srvAfterRestart.closedURIs) > 0
	}, "didClose sent on CloseTab")
}

func TestLSPBridge_LanguageDetectionAndNilLSPBackwardCompat(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"Program.cs", "class Program {}\n", "C#"},
		{"build.cake", "Task(\"Build\");\n", "C#"},
		{"app.py", "def main():\n    pass\n", "Python"},
		{"main.go", "package main\nfunc main() {}\n", "Go"},
		{"lib.rs", "pub fn hi() {}\n", "Rust"},
	}

	ep := New(theme.Dark) // lspMgr == nil!
	defer ep.Close()

	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		_ = os.WriteFile(p, []byte(tc.content), 0o644)
		if err := ep.OpenFile(p, 1, 1); err != nil {
			t.Fatalf("OpenFile(%s): %v", tc.name, err)
		}
		lang := ep.Active().Buf.Language()
		if lang == nil || lang.Name != tc.want {
			t.Fatalf("%s language = %v, want %q", tc.name, lang, tc.want)
		}
	}

	// Calling every public LSP method with lspMgr == nil must be safe (no panics).
	ep.SetLSPConfig(true, true, true)
	ep.GotoDefinition()
	ep.GotoTypeDefinition()
	ep.GotoImplementation()
	ep.FindReferences()
	ep.StartRename()
	ep.OpenCodeActions()
	ep.OpenDocumentSymbols()
	ep.NextDiagnostic()
	ep.PrevDiagnostic()
	ep.RestartLSP()
	ep.ToggleInlayHints()
	ep.ToggleProblemsPanel()
	ep.ToggleOutlinePanel()

	// Offline FormatDocument fallback still formats .go cleanly when lspMgr == nil!
	goPath := filepath.Join(dir, "unfmt.go")
	_ = os.WriteFile(goPath, []byte("package main\nfunc   main(){println(1)}\n"), 0o644)
	if err := ep.OpenFile(goPath, 1, 1); err != nil {
		t.Fatal(err)
	}
	ep.FormatDocument()
	if got := ep.Active().Buf.String(); !strings.Contains(got, "func main() { println(1) }") {
		t.Fatalf("offline FormatDocument fallback failed: %q", got)
	}
}

// Regression test for Defect #1 (#100): ApplyDemoLSPState must NOT be clobbered
// when a real *lsp.Manager is wired and OpenFile's async OpenDocument fires
// Subscribe -> onLSPManagerEvent (whether server is missing or live with empty
// diagnostics/symbols).
func TestLSPBridge_DemoStateNotClobberedByWiredLSPManager(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
	}{
		{name: "missing_server", missing: true},
		{name: "live_server_empty_diags", missing: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n"), 0o644)
			goFile := filepath.Join(dir, "order_service.go")
			src := "package demo\n\nfunc FormatOrder() {\n\tunusedNote := \"draft\"\n\t_ = unusedNote\n}\n"
			_ = os.WriteFile(goFile, []byte(src), 0o644)

			var mgr *lsp.Manager
			var getSrv func() *paneMockLSP
			if tc.missing {
				mgr = lsp.NewManager(lsp.ManagerOptions{
					Registry: lsp.DefaultRegistry(),
					DetectFunc: func(spec lsp.ServerSpec, rootPath string) lsp.DetectedServer {
						return lsp.DetectedServer{Spec: spec, Found: false, InstallHint: spec.InstallHint}
					},
				})
				t.Cleanup(func() { _ = mgr.StopAll(context.Background()) })
			} else {
				mgr, getSrv, _ = newTestLSPManager(t, func(srv *paneMockLSP) {
					srv.supportsPullDiags = true
					srv.pullDiags = nil
					srv.symbols = nil
					srv.inlayHints = nil
				})
			}

			ep := New(theme.Dark)
			ep.SetLSPManager(mgr)
			defer ep.Close()

			// OpenFile fires async lspOpenFile -> mgr.OpenDocument immediately.
			if err := ep.OpenFile(goFile, 4, 2); err != nil {
				t.Fatal(err)
			}
			// Immediately inject deterministic demo LSP state (exact OpenEditorLSPDemo order).
			ep.ApplyDemoLSPState(
				lsp.ServerStatus{
					RootPath:   dir,
					ServerID:   "go",
					ServerName: "gopls",
					State:      lsp.StateReady,
				},
				[]lsp.Diagnostic{
					{
						Range:    lsp.Range{Start: lsp.Position{Line: 3, Character: 1}, End: lsp.Position{Line: 3, Character: 11}},
						Severity: lsp.SeverityError,
						Source:   "gopls",
						Message:  "unusedNote declared and not used",
					},
					{
						Range:    lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 16}},
						Severity: lsp.SeverityWarning,
						Source:   "gopls",
						Message:  "exported function FormatOrder should have comment",
					},
				},
				[]lsp.DocumentSymbol{
					{
						Name:           "FormatOrder",
						Kind:           lsp.SymbolFunction,
						Range:          lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 5, Character: 1}},
						SelectionRange: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 16}},
					},
				},
				[]lsp.Location{
					{URI: lsp.PathToURI(goFile), Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 16}}},
				},
				[]lsp.InlayHint{
					{Position: lsp.Position{Line: 3, Character: 11}, Label: ": string", Kind: lsp.InlayHintType},
				},
			)
			ep.ToggleProblemsPanel()

			tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1000, 620)
			if !tc.missing {
				// Wait for mock server startup and push an explicit empty publishDiagnostics!
				waitUntil(t, 3*time.Second, func() bool {
					tt.Frame()
					return getSrv() != nil
				}, "mock server started")
				getSrv().publishDiagnostics(lsp.PathToURI(goFile), nil)
			}
			// Drain several frames over 150ms so any late Subscribe/OpenDocument callbacks land.
			for range 10 {
				time.Sleep(15 * time.Millisecond)
				tt.Frame()
			}

			f := ep.Active()
			if len(f.St.Diagnostics()) != 2 {
				t.Fatalf("editor diagnostics clobbered: got %d, want 2", len(f.St.Diagnostics()))
			}
			errCnt, warnCnt := ep.diagnosticCounts()
			if errCnt != 1 || warnCnt != 1 {
				t.Fatalf("diagnosticCounts = (%d, %d), want (1, 1)", errCnt, warnCnt)
			}
			if len(f.symbols) != 1 || len(f.inlayHints) != 1 {
				t.Fatalf("demo symbols/inlays clobbered: symbols=%d inlays=%d", len(f.symbols), len(f.inlayHints))
			}
			for _, want := range []string{"gopls", "✕ 1", "⚠ 1", "unusedNote declared and not used", "exported function FormatOrder should have comment"} {
				if !tt.HasText(want) {
					t.Fatalf("rendered UI missing %q; texts=%v", want, tt.Texts())
				}
			}
		})
	}
}

// Regression test for Defect #4 (#100/#101): SetLSPAutoStart(false) prevents
// opening a file (or typing/completing) from auto-spawning a language server
// until the user explicitly invokes RestartLSP() or enables autoStart.
func TestLSPBridge_AutoStartFalseSkipsSpawnUntilRestart(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/autostart\n"), 0o644)
	fileA := filepath.Join(dir, "a.go")
	fileB := filepath.Join(dir, "b.go")
	_ = os.WriteFile(fileA, []byte("package main\n\nfunc alpha() {}\n"), 0o644)
	_ = os.WriteFile(fileB, []byte("package main\n\nfunc beta() {}\n"), 0o644)

	mgr, getSrv, starts := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.symbols = []lsp.DocumentSymbol{
			{
				Name:           "alpha",
				Kind:           lsp.SymbolFunction,
				Range:          lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 2, Character: 15}},
				SelectionRange: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 10}},
			},
		}
	})

	ep := New(theme.Dark)
	ep.lspChangeDebounce = 20 * time.Millisecond
	ep.SetLSPAutoStart(false)
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(fileA, 3, 6); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	// Trigger views, edits, and completion while autoStart=false -> must NOT spawn.
	ep.Active().Buf.Set("package main\n\nfunc alpha() { _ = 1 }\n")
	ep.Active().St.Run(editor.ShowCompletions)
	for range 6 {
		time.Sleep(15 * time.Millisecond)
		tt.Frame()
	}
	if got := starts.Load(); got != 0 {
		t.Fatalf("expected 0 server starts when autoStart=false, got %d", got)
	}
	if ep.Active().lspOpened {
		t.Fatal("file should not be marked lspOpened while no server is running")
	}

	// Explicit RestartLSP() starts the server and opens tracked active file!
	ep.RestartLSP()
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return starts.Load() == 1 && getSrv() != nil && len(ep.Active().symbols) == 1
	}, "RestartLSP explicitly started server and loaded symbols")

	// Opening a second file in the same workspace while autoStart=false attaches
	// to the already-running server without spawning a second server.
	if err := ep.OpenFile(fileB, 1, 1); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		srv := getSrv()
		srv.mu.Lock()
		defer srv.mu.Unlock()
		_, hasB := srv.docs[lsp.NormalizeURI(lsp.PathToURI(fileB))]
		return hasB
	}, "second file attached to already-running server")
	if got := starts.Load(); got != 1 {
		t.Fatalf("expected still 1 server start, got %d", got)
	}

	// Verify toggling SetLSPAutoStart(true) spawns a server for a previously unattached file.
	dir2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir2, "go.mod"), []byte("module example.com/autostart2\n"), 0o644)
	fileC := filepath.Join(dir2, "c.go")
	_ = os.WriteFile(fileC, []byte("package c\n"), 0o644)
	if err := ep.OpenFile(fileC, 1, 1); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := starts.Load(); got != 1 {
		t.Fatalf("file in second workspace auto-spawned with autoStart=false: starts=%d", got)
	}
	ep.SetLSPAutoStart(true)
	waitUntil(t, 3*time.Second, func() bool {
		tt.Frame()
		return starts.Load() == 2
	}, "SetLSPAutoStart(true) started server for unattached file")
}

func TestActiveServerStatusUsesOverriddenParentRoot(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "src", "App")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	slnx := filepath.Join(root, "All.slnx")
	csproj := filepath.Join(subDir, "App.csproj")
	csFile := filepath.Join(subDir, "Program.cs")
	if err := os.WriteFile(slnx, []byte("<Solution/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(csproj, []byte("<Project/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(csFile, []byte("class Program {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, _, _ := newTestLSPManager(t, nil)
	if err := mgr.SetWorkspaceTarget(context.Background(), root, "csharp", slnx); err != nil {
		t.Fatalf("SetWorkspaceTarget: %v", err)
	}

	ep := New(theme.Dark)
	ep.SetLSPManager(mgr)
	ep.SetLSPConfig(true, true, false)
	if err := ep.OpenFile(csFile, 1, 1); err != nil {
		t.Fatal(err)
	}
	st, ok := ep.activeServerStatus()
	if !ok {
		t.Fatal("expected activeServerStatus ok=true")
	}
	if st.State != lsp.StateReady {
		t.Fatalf("activeServerStatus State = %v, want StateReady (root=%s)", st.State, st.RootPath)
	}
	if lsp.NormalizePath(st.RootPath) != lsp.NormalizePath(root) {
		t.Fatalf("activeServerStatus RootPath = %q, want parent root %q", st.RootPath, root)
	}
	if lsp.NormalizePath(st.ActiveTarget) != lsp.NormalizePath(slnx) {
		t.Fatalf("activeServerStatus ActiveTarget = %q, want %q", st.ActiveTarget, slnx)
	}
}
