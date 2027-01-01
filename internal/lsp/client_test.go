package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// mockLSPServer is a full-featured in-process LSP 3.17 test server speaking
// Content-Length JSON-RPC 2.0 over io.Pipe.
type mockLSPServer struct {
	conn *Conn

	mu               sync.Mutex
	syncKind         TextDocumentSyncKind
	includeSaveText  bool
	docs             map[string]string
	openedURIs       []string
	savedTexts       map[string]string
	closedURIs       []string
	watchedChanges   []FileEvent
	initParams       *InitializeParams
	customNotifs     map[string][]json.RawMessage
	configReceived   []any
	shutdownReceived bool
	exitReceived     bool
	cancelWaitCh     chan struct{}
	cancelStartedCh  chan struct{}
	legacySymbols    bool
	legacyHover      bool
	legacyCompletion bool
	pullResultID     string
}

func newMockLSPServer(serverEnd io.ReadWriteCloser, syncKind TextDocumentSyncKind) *mockLSPServer {
	s := &mockLSPServer{
		syncKind:        syncKind,
		includeSaveText: true,
		docs:            make(map[string]string),
		savedTexts:      make(map[string]string),
		customNotifs:    make(map[string][]json.RawMessage),
		cancelWaitCh:    make(chan struct{}, 1),
		cancelStartedCh: make(chan struct{}, 1),
		pullResultID:    "diag-v1",
	}
	s.conn = NewConn(serverEnd, RPCHandlerFuncs{
		OnRequest:      s.handleRequest,
		OnNotification: s.handleNotification,
	})
	s.conn.Start()
	return s
}

func (s *mockLSPServer) Close() {
	_ = s.conn.Close()
}

func (s *mockLSPServer) handleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		var p InitializeParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		s.initParams = &p
		syncKind := s.syncKind
		incSave := s.includeSaveText
		s.mu.Unlock()
		return InitializeResult{
			ServerInfo: &ServerInfo{Name: "mock-lsp", Version: "1.0.0"},
			Capabilities: ServerCapabilities{
				PositionEncoding: "utf-16",
				TextDocumentSync: &TextDocumentSyncOptions{
					OpenClose: true,
					Change:    syncKind,
					Save:      &SaveOptions{IncludeText: incSave},
				},
				CompletionProvider: &CompletionOptions{
					TriggerCharacters: []string{".", ":"},
					ResolveProvider:   true,
				},
				HoverProvider:                   CapabilityFlag{Enabled: true},
				SignatureHelpProvider:           &SignatureHelpOptions{TriggerCharacters: []string{"(", ","}},
				DefinitionProvider:              CapabilityFlag{Enabled: true},
				TypeDefinitionProvider:          CapabilityFlag{Enabled: true},
				ImplementationProvider:          CapabilityFlag{Enabled: true},
				ReferencesProvider:              CapabilityFlag{Enabled: true},
				DocumentSymbolProvider:          CapabilityFlag{Enabled: true},
				WorkspaceSymbolProvider:         CapabilityFlag{Enabled: true},
				CodeActionProvider:              CapabilityFlag{Enabled: true},
				DocumentFormattingProvider:      CapabilityFlag{Enabled: true},
				DocumentRangeFormattingProvider: CapabilityFlag{Enabled: true},
				RenameProvider:                  RenameOptions{Enabled: true, PrepareProvider: true},
				FoldingRangeProvider:            CapabilityFlag{Enabled: true},
				InlayHintProvider:               CapabilityFlag{Enabled: true},
				DiagnosticProvider: &DiagnosticOptions{
					Identifier: "mock-pull",
				},
				ExecuteCommandProvider: &ExecuteCommandOptions{Commands: []string{"mock.fix"}},
			},
		}, nil

	case "shutdown":
		s.mu.Lock()
		s.shutdownReceived = true
		s.mu.Unlock()
		return nil, nil

	case "textDocument/completion":
		s.mu.Lock()
		legacy := s.legacyCompletion
		s.mu.Unlock()
		items := []CompletionItem{
			{
				Label:            "Println",
				Kind:             CompletionKindFunction,
				Detail:           "func(a ...any)",
				InsertText:       "Println($1)",
				InsertTextFormat: InsertTextFormatSnippet,
				Data:             json.RawMessage(`{"id":"println"}`),
			},
		}
		if legacy {
			return items, nil
		}
		return CompletionList{IsIncomplete: false, Items: items}, nil

	case "completionItem/resolve":
		var item CompletionItem
		_ = json.Unmarshal(params, &item)
		item.Documentation = MarkupContent{Kind: MarkupMarkdown, Value: "Prints formatted output."}
		return item, nil

	case "textDocument/hover":
		s.mu.Lock()
		legacy := s.legacyHover
		s.mu.Unlock()
		if legacy {
			return map[string]any{
				"contents": []any{
					map[string]any{"language": "go", "value": "func Hello() string"},
					"Returns a greeting.",
				},
			}, nil
		}
		return Hover{
			Contents: MarkupContent{Kind: MarkupMarkdown, Value: "**Hello** doc"},
			Range:    &Range{Start: Position{0, 0}, End: Position{0, 5}},
		}, nil

	case "textDocument/definition":
		var p TextDocumentPositionParams
		_ = json.Unmarshal(params, &p)
		return []LocationLink{{
			TargetURI:            p.TextDocument.URI,
			TargetRange:          Range{Start: Position{0, 0}, End: Position{0, 10}},
			TargetSelectionRange: Range{Start: Position{0, 5}, End: Position{0, 10}},
		}}, nil

	case "textDocument/typeDefinition":
		var p TextDocumentPositionParams
		_ = json.Unmarshal(params, &p)
		return Location{URI: p.TextDocument.URI, Range: Range{Start: Position{2, 0}, End: Position{2, 8}}}, nil

	case "textDocument/implementation":
		var p TextDocumentPositionParams
		_ = json.Unmarshal(params, &p)
		return []Location{{URI: p.TextDocument.URI, Range: Range{Start: Position{4, 0}, End: Position{4, 12}}}}, nil

	case "textDocument/references":
		var p ReferenceParams
		_ = json.Unmarshal(params, &p)
		locs := []Location{
			{URI: p.TextDocument.URI, Range: Range{Start: Position{1, 2}, End: Position{1, 5}}},
		}
		if p.Context.IncludeDeclaration {
			locs = append([]Location{{URI: p.TextDocument.URI, Range: Range{Start: Position{0, 5}, End: Position{0, 8}}}}, locs...)
		}
		return locs, nil

	case "textDocument/documentSymbol":
		var p DocumentSymbolParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		legacy := s.legacySymbols
		s.mu.Unlock()
		if legacy {
			return []SymbolInformation{{
				Name:          "OldSym",
				Kind:          SymbolFunction,
				Location:      Location{URI: p.TextDocument.URI, Range: Range{Start: Position{0, 0}, End: Position{0, 6}}},
				ContainerName: "pkg",
			}}, nil
		}
		return []DocumentSymbol{{
			Name:           "Greeter",
			Kind:           SymbolStruct,
			Range:          Range{Start: Position{0, 0}, End: Position{5, 1}},
			SelectionRange: Range{Start: Position{0, 5}, End: Position{0, 12}},
			Children: []DocumentSymbol{{
				Name:           "Hello",
				Kind:           SymbolMethod,
				Range:          Range{Start: Position{1, 0}, End: Position{3, 1}},
				SelectionRange: Range{Start: Position{1, 5}, End: Position{1, 10}},
			}},
		}}, nil

	case "workspace/symbol":
		var p WorkspaceSymbolParams
		_ = json.Unmarshal(params, &p)
		return []SymbolInformation{{
			Name:     "Match_" + p.Query,
			Kind:     SymbolFunction,
			Location: Location{URI: "file:///E:/ws/main.go", Range: Range{Start: Position{0, 0}, End: Position{0, 4}}},
		}}, nil

	case "textDocument/signatureHelp":
		active := 1
		return SignatureHelp{
			ActiveSignature: 0,
			ActiveParameter: 1,
			Signatures: []SignatureInformation{{
				Label:         "Add(a int, b int) int",
				Documentation: "Adds two ints.",
				Parameters: []ParameterInformation{
					{Label: "a int"},
					{Label: "b int"},
				},
				ActiveParameter: &active,
			}},
		}, nil

	case "textDocument/prepareRename":
		return map[string]any{
			"range":       Range{Start: Position{0, 5}, End: Position{0, 8}},
			"placeholder": "foo",
		}, nil

	case "textDocument/rename":
		var p RenameParams
		_ = json.Unmarshal(params, &p)
		return WorkspaceEdit{
			Changes: map[DocumentURI][]TextEdit{
				p.TextDocument.URI: {
					{Range: Range{Start: Position{0, 5}, End: Position{0, 8}}, NewText: p.NewName},
				},
			},
		}, nil

	case "textDocument/codeAction":
		var p CodeActionParams
		_ = json.Unmarshal(params, &p)
		return []any{
			CodeAction{
				Title:       "Fix unused var",
				Kind:        CodeActionQuickFix,
				IsPreferred: true,
				Edit: &WorkspaceEdit{
					Changes: map[DocumentURI][]TextEdit{
						p.TextDocument.URI: {{Range: p.Range, NewText: "_"}},
					},
				},
			},
			Command{
				Title:   "Run legacy fix",
				Command: "mock.fix",
			},
		}, nil

	case "workspace/executeCommand":
		var p ExecuteCommandParams
		_ = json.Unmarshal(params, &p)
		return map[string]any{"ran": p.Command}, nil

	case "textDocument/formatting":
		return []TextEdit{
			{Range: Range{Start: Position{0, 0}, End: Position{0, 3}}, NewText: "FMT"},
		}, nil

	case "textDocument/rangeFormatting":
		var p DocumentRangeFormattingParams
		_ = json.Unmarshal(params, &p)
		return []TextEdit{
			{Range: p.Range, NewText: "RANGE_FMT"},
		}, nil

	case "textDocument/inlayHint":
		return []InlayHint{
			{Position: Position{0, 4}, Label: ": int", Kind: InlayHintType},
			{
				Position: Position{1, 8},
				Label: []InlayHintLabelPart{
					{Value: "count"},
					{Value: ":"},
				},
				Kind: InlayHintParameter,
			},
		}, nil

	case "textDocument/foldingRange":
		return []FoldingRange{
			{StartLine: 0, EndLine: 10, Kind: "region"},
		}, nil

	case "textDocument/diagnostic":
		var p DocumentDiagnosticParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		rid := s.pullResultID
		s.mu.Unlock()
		if p.PreviousResultID == rid {
			return DocumentDiagnosticReport{
				Kind:     DiagnosticReportUnchanged,
				ResultID: rid,
			}, nil
		}
		return DocumentDiagnosticReport{
			Kind:     DiagnosticReportFull,
			ResultID: rid,
			Items: []Diagnostic{{
				Range:    Range{Start: Position{0, 0}, End: Position{0, 3}},
				Severity: SeverityWarning,
				Code:     "CS0168",
				Source:   "roslyn",
				Message:  "unused variable",
			}},
		}, nil

	case "test/slowCancel":
		s.cancelStartedCh <- struct{}{}
		<-ctx.Done()
		s.cancelWaitCh <- struct{}{}
		return nil, ctx.Err()

	default:
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "unhandled: " + method}
	}
}

func (s *mockLSPServer) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "textDocument/didOpen":
		var p DidOpenTextDocumentParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		s.docs[p.TextDocument.URI] = p.TextDocument.Text
		s.openedURIs = append(s.openedURIs, p.TextDocument.URI)
		s.mu.Unlock()

	case "textDocument/didChange":
		var p DidChangeTextDocumentParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		cur := s.docs[p.TextDocument.URI]
		for _, ch := range p.ContentChanges {
			if ch.Range == nil {
				cur = ch.Text
			} else {
				updated, err := ApplyTextEdits(cur, []TextEdit{{Range: *ch.Range, NewText: ch.Text}})
				if err == nil {
					cur = updated
				}
			}
		}
		s.docs[p.TextDocument.URI] = cur
		s.mu.Unlock()

	case "textDocument/didSave":
		var p DidSaveTextDocumentParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		if p.Text != nil {
			s.savedTexts[p.TextDocument.URI] = *p.Text
		}
		s.mu.Unlock()

	case "textDocument/didClose":
		var p DidCloseTextDocumentParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		delete(s.docs, p.TextDocument.URI)
		s.closedURIs = append(s.closedURIs, p.TextDocument.URI)
		s.mu.Unlock()

	case "workspace/didChangeWatchedFiles":
		var p DidChangeWatchedFilesParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		s.watchedChanges = append(s.watchedChanges, p.Changes...)
		s.mu.Unlock()

	case "workspace/didChangeConfiguration":
		var p DidChangeConfigurationParams
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		s.configReceived = append(s.configReceived, p.Settings)
		s.mu.Unlock()

	case "exit":
		s.mu.Lock()
		s.exitReceived = true
		s.mu.Unlock()
		_ = s.conn.Close()

	default:
		s.mu.Lock()
		s.customNotifs[method] = append(s.customNotifs[method], params)
		s.mu.Unlock()
	}
}

func (s *mockLSPServer) docText(uri string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.docs[uri]
}

func TestClient_FullLifecycle(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "main.go")
	fileURI := PathToURI(filePath)

	clientEnd, serverEnd := NewPipePair()
	stderrR, stderrW := io.Pipe()
	server := newMockLSPServer(serverEnd, SyncIncremental)
	defer server.Close()

	var (
		mu          sync.Mutex
		diagEvents  []PublishDiagnosticsParams
		statusHist  []ClientStatus
		logMessages []string
		showMsgs    []string
		applyCalled bool
	)
	diagCh := make(chan PublishDiagnosticsParams, 4)
	statusCh := make(chan ClientStatus, 16)

	client := NewClient(ClientOptions{
		ServerID:   "go",
		ServerName: "Go",
		RootPath:   root,
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			return NewStreamTransport(clientEnd, stderrR), nil
		}),
		InitOptions: map[string]any{"staticcheck": true},
		Settings: map[string]any{
			"gopls": map[string]any{
				"staticcheck": true,
			},
			"python": map[string]any{
				"analysis": map[string]any{"diagnosticMode": "workspace"},
			},
		},
		OnDiagnostics: func(uri string, version *int, diags []Diagnostic) {
			ev := PublishDiagnosticsParams{URI: uri, Version: version, Diagnostics: diags}
			mu.Lock()
			diagEvents = append(diagEvents, ev)
			mu.Unlock()
			select {
			case diagCh <- ev:
			default:
			}
		},
		OnStatus: func(st ClientStatus) {
			mu.Lock()
			statusHist = append(statusHist, st)
			mu.Unlock()
			select {
			case statusCh <- st:
			default:
			}
		},
		OnLog: func(level MessageType, msg string) {
			mu.Lock()
			logMessages = append(logMessages, msg)
			mu.Unlock()
		},
		OnShowMessage: func(level MessageType, msg string) {
			mu.Lock()
			showMsgs = append(showMsgs, msg)
			mu.Unlock()
		},
		OnApplyEdit: func(ctx context.Context, params ApplyWorkspaceEditParams) ApplyWorkspaceEditResult {
			mu.Lock()
			applyCalled = true
			mu.Unlock()
			return ApplyWorkspaceEditResult{Applied: true}
		},
	})

	ctx := context.Background()
	if err := client.Start(ctx); err != nil {
		t.Fatalf("Client.Start: %v", err)
	}
	if client.State() != StateReady {
		t.Fatalf("state after Start = %v, want Ready", client.State())
	}
	if info := client.ServerInfo(); info == nil || info.Name != "mock-lsp" {
		t.Fatalf("ServerInfo = %+v", info)
	}
	if client.Capabilities().SyncKind() != SyncIncremental {
		t.Fatalf("SyncKind = %v, want Incremental", client.Capabilities().SyncKind())
	}

	// Verify stderr draining logs cleanly.
	_, _ = stderrW.Write([]byte("mock stderr info\n"))
	_ = stderrW.Close()

	// Document lifecycle: DidOpen + incremental DidChange (with emoji & CRLF!) + DidSave + DidChangeWatchedFiles.
	if err := client.DidOpen(fileURI, "go", 1, "func foo() {\r\n\t// 🚀\r\n}"); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}
	edited := "func bar() {\r\n\t// 🚀 updated\r\n}"
	if err := client.DidChange(fileURI, 2, edited); err != nil {
		t.Fatalf("DidChange: %v", err)
	}
	if err := client.DidSave(fileURI, &edited); err != nil {
		t.Fatalf("DidSave: %v", err)
	}
	if err := client.DidChangeWatchedFiles([]FileEvent{{URI: fileURI, Type: FileChanged}}); err != nil {
		t.Fatalf("DidChangeWatchedFiles: %v", err)
	}

	// Wait briefly by issuing a synchronous RPC so all prior notifications have been processed.
	hover, err := client.Hover(ctx, fileURI, Position{0, 5})
	if err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if hover == nil || hover.Contents.Value != "**Hello** doc" {
		t.Fatalf("Hover = %+v", hover)
	}
	if gotDoc := server.docText(fileURI); gotDoc != edited {
		t.Fatalf("incremental sync server doc = %q, want %q", gotDoc, edited)
	}

	// Legacy MarkedString array hover normalization.
	server.mu.Lock()
	server.legacyHover = true
	server.mu.Unlock()
	hover2, err := client.Hover(ctx, fileURI, Position{0, 5})
	if err != nil || hover2 == nil || !strings.Contains(hover2.Contents.Value, "```go\nfunc Hello() string\n```") {
		t.Fatalf("legacy hover normalization failed: %+v, err=%v", hover2, err)
	}

	// Completion + ResolveCompletion.
	comp, err := client.Completion(ctx, fileURI, Position{0, 6}, &CompletionContext{TriggerKind: TriggerInvoked})
	if err != nil || len(comp.Items) != 1 || comp.Items[0].Label != "Println" {
		t.Fatalf("Completion = %+v, err=%v", comp, err)
	}
	resolved, err := client.ResolveCompletion(ctx, comp.Items[0])
	if err != nil || resolved.DocumentationText() != "Prints formatted output." {
		t.Fatalf("ResolveCompletion = %+v, err=%v", resolved, err)
	}

	// Legacy []CompletionItem form.
	server.mu.Lock()
	server.legacyCompletion = true
	server.mu.Unlock()
	comp2, err := client.Completion(ctx, fileURI, Position{0, 6}, nil)
	if err != nil || len(comp2.Items) != 1 {
		t.Fatalf("legacy Completion = %+v, err=%v", comp2, err)
	}

	// Definition (LocationLink), TypeDefinition (single Location), Implementation ([]Location), References.
	defs, err := client.Definition(ctx, fileURI, Position{0, 5})
	if err != nil || len(defs) != 1 || defs[0].Range.Start.Character != 5 {
		t.Fatalf("Definition = %+v, err=%v", defs, err)
	}
	tdefs, err := client.TypeDefinition(ctx, fileURI, Position{0, 5})
	if err != nil || len(tdefs) != 1 || tdefs[0].Range.Start.Line != 2 {
		t.Fatalf("TypeDefinition = %+v, err=%v", tdefs, err)
	}
	impls, err := client.Implementation(ctx, fileURI, Position{0, 5})
	if err != nil || len(impls) != 1 || impls[0].Range.Start.Line != 4 {
		t.Fatalf("Implementation = %+v, err=%v", impls, err)
	}
	refs, err := client.References(ctx, fileURI, Position{0, 5}, true)
	if err != nil || len(refs) != 2 {
		t.Fatalf("References = %+v, err=%v", refs, err)
	}

	// DocumentSymbols (hierarchical + legacy flat SymbolInformation) and WorkspaceSymbols.
	syms, err := client.DocumentSymbols(ctx, fileURI)
	if err != nil || len(syms) != 1 || len(syms[0].Children) != 1 || syms[0].Children[0].Name != "Hello" {
		t.Fatalf("DocumentSymbols = %+v, err=%v", syms, err)
	}
	server.mu.Lock()
	server.legacySymbols = true
	server.mu.Unlock()
	flatSyms, err := client.DocumentSymbols(ctx, fileURI)
	if err != nil || len(flatSyms) != 1 || flatSyms[0].Name != "OldSym" {
		t.Fatalf("legacy DocumentSymbols = %+v, err=%v", flatSyms, err)
	}
	wsSyms, err := client.WorkspaceSymbols(ctx, "Init")
	if err != nil || len(wsSyms) != 1 || wsSyms[0].Name != "Match_Init" {
		t.Fatalf("WorkspaceSymbols = %+v, err=%v", wsSyms, err)
	}

	// SignatureHelp.
	sig, err := client.SignatureHelp(ctx, fileURI, Position{0, 8}, nil)
	if err != nil || sig == nil || len(sig.Signatures) != 1 || sig.ActiveParameter != 1 {
		t.Fatalf("SignatureHelp = %+v, err=%v", sig, err)
	}

	// PrepareRename + Rename.
	prep, err := client.PrepareRename(ctx, fileURI, Position{0, 5})
	if err != nil || prep == nil || prep.Placeholder != "foo" {
		t.Fatalf("PrepareRename = %+v, err=%v", prep, err)
	}
	we, err := client.Rename(ctx, fileURI, Position{0, 5}, "baz")
	if err != nil || we == nil || len(we.Changes[fileURI]) != 1 {
		t.Fatalf("Rename = %+v, err=%v", we, err)
	}

	// CodeAction (mixed CodeAction + bare Command) + ExecuteCommand.
	actions, err := client.CodeAction(ctx, fileURI, Range{Start: Position{0, 0}, End: Position{0, 3}}, nil, nil)
	if err != nil || len(actions) != 2 || !actions[0].IsPreferred || actions[1].Command == nil || actions[1].Command.Command != "mock.fix" {
		t.Fatalf("CodeAction = %+v, err=%v", actions, err)
	}
	execRes, err := client.ExecuteCommand(ctx, "mock.fix", nil)
	if err != nil || execRes == nil {
		t.Fatalf("ExecuteCommand = %+v, err=%v", execRes, err)
	}

	// Formatting + RangeFormatting.
	fmtEdits, err := client.Formatting(ctx, fileURI, FormattingOptions{TabSize: 4, InsertSpaces: false})
	if err != nil || len(fmtEdits) != 1 || fmtEdits[0].NewText != "FMT" {
		t.Fatalf("Formatting = %+v, err=%v", fmtEdits, err)
	}
	rngEdits, err := client.RangeFormatting(ctx, fileURI, Range{Start: Position{0, 0}, End: Position{0, 2}}, FormattingOptions{TabSize: 2, InsertSpaces: true})
	if err != nil || len(rngEdits) != 1 || rngEdits[0].NewText != "RANGE_FMT" {
		t.Fatalf("RangeFormatting = %+v, err=%v", rngEdits, err)
	}

	// InlayHints (string & LabelPart slice).
	hints, err := client.InlayHints(ctx, fileURI, Range{Start: Position{0, 0}, End: Position{10, 0}})
	if err != nil || len(hints) != 2 || hints[0].LabelText() != ": int" || hints[1].LabelText() != "count:" {
		t.Fatalf("InlayHints = %+v, err=%v", hints, err)
	}

	// FoldingRanges.
	folds, err := client.FoldingRanges(ctx, fileURI)
	if err != nil || len(folds) != 1 || folds[0].EndLine != 10 {
		t.Fatalf("FoldingRanges = %+v, err=%v", folds, err)
	}

	// Push diagnostics (textDocument/publishDiagnostics).
	ver := 2
	if err := server.conn.Notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:     fileURI,
		Version: &ver,
		Diagnostics: []Diagnostic{{
			Range:    Range{Start: Position{0, 0}, End: Position{0, 4}},
			Severity: SeverityError,
			Code:     42,
			Source:   "gopls",
			Message:  "undefined: bar",
		}},
	}); err != nil {
		t.Fatalf("server publishDiagnostics: %v", err)
	}
	select {
	case ev := <-diagCh:
		if len(ev.Diagnostics) != 1 || ev.Diagnostics[0].CodeString() != "42" {
			t.Fatalf("push diag = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for push diagnostics")
	}
	if cached := client.Diagnostics(filePath); len(cached) != 1 {
		t.Fatalf("client.Diagnostics = %+v", cached)
	}

	// Pull diagnostics (LSP 3.17 textDocument/diagnostic: full then unchanged).
	report, err := client.PullDiagnostics(ctx, fileURI, "")
	if err != nil || report.Kind != DiagnosticReportFull || len(report.Items) != 1 || report.Items[0].CodeString() != "CS0168" {
		t.Fatalf("PullDiagnostics(full) = %+v, err=%v", report, err)
	}
	report2, err := client.PullDiagnostics(ctx, fileURI, report.ResultID)
	if err != nil || report2.Kind != DiagnosticReportUnchanged {
		t.Fatalf("PullDiagnostics(unchanged) = %+v, err=%v", report2, err)
	}

	// Server -> Client requests: workDoneProgress/create, registerCapability, workspaceFolders, configuration, applyEdit.
	if err := server.conn.Call(ctx, "window/workDoneProgress/create", WorkDoneProgressCreateParams{Token: "idx-1"}, nil); err != nil {
		t.Fatalf("workDoneProgress/create: %v", err)
	}
	if err := server.conn.Call(ctx, "client/registerCapability", RegistrationParams{
		Registrations: []Registration{{ID: "reg-diag", Method: "textDocument/diagnostic"}},
	}, nil); err != nil {
		t.Fatalf("registerCapability: %v", err)
	}
	var folders []WorkspaceFolder
	if err := server.conn.Call(ctx, "workspace/workspaceFolders", nil, &folders); err != nil || len(folders) != 1 {
		t.Fatalf("workspaceFolders = %+v, err=%v", folders, err)
	}
	var cfgRes []any
	if err := server.conn.Call(ctx, "workspace/configuration", ConfigurationParams{
		Items: []ConfigurationItem{
			{Section: "gopls"},
			{Section: "python.analysis"},
			{Section: "missing.section"},
		},
	}, &cfgRes); err != nil || len(cfgRes) != 3 {
		t.Fatalf("workspace/configuration = %+v, err=%v", cfgRes, err)
	}
	if m, ok := cfgRes[1].(map[string]any); !ok || m["diagnosticMode"] != "workspace" {
		t.Fatalf("dotted config lookup failed: %+v", cfgRes[1])
	}
	if cfgRes[2] != nil {
		t.Fatalf("expected nil for missing config section, got %+v", cfgRes[2])
	}

	var editRes ApplyWorkspaceEditResult
	if err := server.conn.Call(ctx, "workspace/applyEdit", ApplyWorkspaceEditParams{Label: "auto-fix"}, &editRes); err != nil || !editRes.Applied {
		t.Fatalf("workspace/applyEdit = %+v, err=%v", editRes, err)
	}
	mu.Lock()
	if !applyCalled {
		t.Fatal("OnApplyEdit callback was not invoked")
	}
	mu.Unlock()

	// $/progress lifecycle: begin -> report -> end transitions Ready -> Indexing -> Ready!
	pct50 := 50
	_ = server.conn.Notify("$/progress", ProgressParams{
		Token: "idx-1",
		Value: json.RawMessage(`{"kind":"begin","title":"Indexing","message":"Loading workspace","percentage":10}`),
	})
	_ = server.conn.Notify("$/progress", ProgressParams{
		Token: "idx-1",
		Value: json.RawMessage(`{"kind":"report","message":"Analyzing packages","percentage":50}`),
	})
	// Wait until client reaches StateIndexing with 50%.
	deadline := time.Now().Add(2 * time.Second)
	sawIndexing := false
	for time.Now().Before(deadline) {
		st := client.Status()
		if st.State == StateIndexing && st.Percent != nil && *st.Percent == pct50 && strings.Contains(st.Message, "Analyzing packages") {
			sawIndexing = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sawIndexing {
		t.Fatalf("never observed StateIndexing with 50%%; status=%+v", client.Status())
	}

	_ = server.conn.Notify("$/progress", ProgressParams{
		Token: "idx-1",
		Value: json.RawMessage(`{"kind":"end"}`),
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && client.State() != StateReady {
		time.Sleep(5 * time.Millisecond)
	}
	if client.State() != StateReady {
		t.Fatalf("expected StateReady after progress end, got %v", client.State())
	}

	// window/showMessage & window/logMessage.
	_ = server.conn.Notify("window/showMessage", ShowMessageParams{Type: MessageInfo, Message: "hello user"})
	_ = server.conn.Notify("window/logMessage", LogMessageParams{Type: MessageLog, Message: "debug line"})

	// Request cancellation via context.
	cCtx, cCancel := context.WithCancel(ctx)
	callErrCh := make(chan error, 1)
	go func() {
		callErrCh <- client.CallRaw(cCtx, "test/slowCancel", nil, nil)
	}()
	<-server.cancelStartedCh
	cCancel()
	if err := <-callErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	select {
	case <-server.cancelWaitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not observe $/cancelRequest")
	}

	// DidClose + graceful Shutdown.
	if err := client.DidClose(fileURI); err != nil {
		t.Fatalf("DidClose: %v", err)
	}
	if err := client.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if client.State() != StateStopped {
		t.Fatalf("state after Shutdown = %v, want Stopped", client.State())
	}

	// Wait briefly for server exit notification.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		server.mu.Lock()
		done := server.shutdownReceived && server.exitReceived
		server.mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	server.mu.Lock()
	if !server.shutdownReceived || !server.exitReceived {
		t.Errorf("graceful shutdown incomplete: shutdown=%v exit=%v", server.shutdownReceived, server.exitReceived)
	}
	server.mu.Unlock()

	mu.Lock()
	if len(showMsgs) == 0 || showMsgs[0] != "hello user" {
		t.Errorf("showMsgs = %v", showMsgs)
	}
	if len(logMessages) == 0 {
		t.Errorf("expected log messages")
	}
	mu.Unlock()
}

func TestClient_FullSyncFallback(t *testing.T) {
	root := t.TempDir()
	uri := PathToURI(filepath.Join(root, "app.py"))

	clientEnd, serverEnd := NewPipePair()
	server := newMockLSPServer(serverEnd, SyncFull)
	defer server.Close()

	client := NewClient(ClientOptions{
		ServerID: "python",
		RootPath: root,
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			return NewStreamTransport(clientEnd, nil), nil
		}),
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Shutdown(context.Background())

	if err := client.DidOpen(uri, "python", 1, "x = 1\n"); err != nil {
		t.Fatal(err)
	}
	if err := client.DidChange(uri, 2, "x = 2\ny = 3\n"); err != nil {
		t.Fatal(err)
	}
	// Sync barrier via Hover.
	_, _ = client.Hover(context.Background(), uri, Position{0, 0})
	if got := server.docText(uri); got != "x = 2\ny = 3\n" {
		t.Fatalf("full sync doc = %q", got)
	}
}

func TestClientStartSurfacesStderrTailOnFailure(t *testing.T) {
	clientEnd, serverEnd := NewPipePair()
	stderrR, stderrW := io.Pipe()
	client := NewClient(ClientOptions{
		ServerID: "csharp",
		RootPath: t.TempDir(),
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			go func() {
				_, _ = io.WriteString(stderrW, "Unrecognized option '-s'\nUse 'csharp-ls server --stdio'\n")
				_ = stderrW.Close()
				_ = serverEnd.Close()
			}()
			return NewStreamTransport(clientEnd, stderrR), nil
		}),
	})
	err := client.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail when server closes immediately")
	}
	if !strings.Contains(err.Error(), "Unrecognized option '-s'") {
		t.Fatalf("expected stderr tail in error, got: %v", err)
	}
	if st := client.Status(); st.State != StateError || !strings.Contains(st.Error, "Use 'csharp-ls server --stdio'") {
		t.Fatalf("expected stderr tail in Status.Error, got: %+v", st)
	}
}
