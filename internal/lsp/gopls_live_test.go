package lsp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func requireLiveGopls(t *testing.T) DetectedServer {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping live gopls test in -short mode")
	}
	det := DetectServer(GoServerSpec())
	if !det.Found {
		t.Skip("gopls not installed on this machine")
	}
	return det
}

func posOf(t *testing.T, text, needle string) Position {
	t.Helper()
	idx := strings.Index(text, needle)
	if idx < 0 {
		t.Fatalf("needle %q not found in text:\n%s", needle, text)
	}
	return UTF8OffsetToPosition(text, idx)
}

func TestLiveGopls_AllLSPFeaturesTempModule(t *testing.T) {
	det := requireLiveGopls(t)
	t.Logf("using gopls: %s", det.Command)

	root := t.TempDir()
	calcDir := filepath.Join(root, "pkg", "calc")
	if err := os.MkdirAll(calcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	goMod := "module example.com/livegopls\n\ngo 1.24\n"
	calcSrc := `package calc

// Greeter greets a user by name.
type Greeter interface {
	Greet(name string) string
}

// FriendlyGreeter is a concrete Greeter implementation.
type FriendlyGreeter struct{}

func (FriendlyGreeter) Greet(name string) string {
	return "Hello, " + name
}

// Add returns the sum of two integers.
func Add(a, b int) int {
	return a + b
}
`
	mainSrc := `package main

import (
	"fmt"

	"example.com/livegopls/pkg/calc"
)

func main() {
	sum := calc.Add(1, 2)
	var g calc.Greeter = calc.FriendlyGreeter{}
	fmt.Println(sum, g.Greet("world"))
}
`
	goModPath := filepath.Join(root, "go.mod")
	calcPath := filepath.Join(calcDir, "calc.go")
	mainPath := filepath.Join(root, "main.go")
	mustWriteFile(t, goModPath, goMod)
	mustWriteFile(t, calcPath, calcSrc)
	mustWriteFile(t, mainPath, mainSrc)

	mgr := NewManager(ManagerOptions{
		InitTimeout: 45 * time.Second,
		OnLog: func(rootPath, serverID string, level MessageType, msg string) {
			if level == MessageError {
				t.Logf("[%s err] %s", serverID, msg)
			}
		},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.StopAll(ctx)
	})

	ctx := context.Background()
	t0 := time.Now()
	client, err := mgr.EnsureDocumentOpen(ctx, mainPath, mainSrc, 1)
	if err != nil {
		t.Fatalf("EnsureDocumentOpen(main.go): %v", err)
	}
	if _, err := mgr.EnsureDocumentOpen(ctx, calcPath, calcSrc, 1); err != nil {
		t.Fatalf("EnsureDocumentOpen(calc.go): %v", err)
	}
	t.Logf("startup + didOpen: %v (state=%s)", time.Since(t0), client.State())
	if st := client.State(); st != StateReady && st != StateIndexing {
		t.Fatalf("unexpected client state: %s", st)
	}

	mainURI := PathToURI(mainPath)
	calcURI := PathToURI(calcPath)
	addCallPos := posOf(t, mainSrc, "Add(1, 2)")
	addDefPos := posOf(t, calcSrc, "Add(a, b")
	greetIfacePos := posOf(t, calcSrc, "Greet(name string) string\n}")

	// 1. Hover
	t1 := time.Now()
	hov, err := client.Hover(ctx, mainURI, addCallPos)
	if err != nil || hov == nil || !strings.Contains(hov.Contents.Value, "Add") {
		t.Fatalf("Hover failed: hov=%+v err=%v", hov, err)
	}
	t.Logf("Hover: %v (%q)", time.Since(t1), strings.Split(hov.Contents.Value, "\n")[0])

	// 2. Definition
	t1 = time.Now()
	defs, err := client.Definition(ctx, mainURI, addCallPos)
	if err != nil || len(defs) == 0 {
		t.Fatalf("Definition failed: defs=%+v err=%v", defs, err)
	}
	if NormalizePath(URIToPath(defs[0].URI)) != NormalizePath(calcPath) {
		t.Fatalf("Definition jumped to %s, want %s", URIToPath(defs[0].URI), calcPath)
	}
	t.Logf("Definition: %v -> %s:%d", time.Since(t1), filepath.Base(URIToPath(defs[0].URI)), defs[0].Range.Start.Line+1)

	// 3. Implementation
	t1 = time.Now()
	impls, err := client.Implementation(ctx, calcURI, greetIfacePos)
	if err != nil || len(impls) == 0 {
		t.Fatalf("Implementation failed: impls=%+v err=%v", impls, err)
	}
	t.Logf("Implementation: %v -> %d target(s), first line %d", time.Since(t1), len(impls), impls[0].Range.Start.Line+1)

	// 4. References
	t1 = time.Now()
	refs, err := client.References(ctx, calcURI, addDefPos, true)
	if err != nil || len(refs) < 2 {
		t.Fatalf("References failed: refs=%+v err=%v", refs, err)
	}
	hasCalc, hasMain := false, false
	for _, r := range refs {
		np := NormalizePath(URIToPath(r.URI))
		if np == NormalizePath(calcPath) {
			hasCalc = true
		}
		if np == NormalizePath(mainPath) {
			hasMain = true
		}
	}
	if !hasCalc || !hasMain {
		t.Fatalf("References missing cross-file hits (calc=%v main=%v): %+v", hasCalc, hasMain, refs)
	}
	t.Logf("References: %v -> %d hit(s) across calc.go & main.go", time.Since(t1), len(refs))

	// 5. Completion
	t1 = time.Now()
	compPos := Position{Line: addCallPos.Line, Character: addCallPos.Character}
	compList, err := client.Completion(ctx, mainURI, compPos, &CompletionContext{TriggerKind: TriggerInvoked})
	if err != nil || compList == nil || len(compList.Items) == 0 {
		t.Fatalf("Completion failed: list=%+v err=%v", compList, err)
	}
	foundAdd := false
	for _, it := range compList.Items {
		if strings.HasPrefix(it.Label, "Add") {
			foundAdd = true
			break
		}
	}
	if !foundAdd {
		t.Fatalf("Completion did not include Add; got %d items", len(compList.Items))
	}
	t.Logf("Completion: %v -> %d item(s)", time.Since(t1), len(compList.Items))

	// 6. SignatureHelp
	t1 = time.Now()
	sigPos := Position{Line: addCallPos.Line, Character: addCallPos.Character + 4} // right after "Add("
	sigHelp, err := client.SignatureHelp(ctx, mainURI, sigPos, &SignatureHelpContext{TriggerKind: SignatureTriggerInvoked})
	if err != nil || sigHelp == nil || len(sigHelp.Signatures) == 0 || !strings.Contains(sigHelp.Signatures[0].Label, "Add") {
		t.Fatalf("SignatureHelp failed: sig=%+v err=%v", sigHelp, err)
	}
	t.Logf("SignatureHelp: %v -> %q", time.Since(t1), sigHelp.Signatures[0].Label)

	// 7. DocumentSymbols
	t1 = time.Now()
	syms, err := client.DocumentSymbols(ctx, calcURI)
	if err != nil || len(syms) == 0 {
		t.Fatalf("DocumentSymbols failed: syms=%+v err=%v", syms, err)
	}
	symNames := map[string]bool{}
	for _, s := range syms {
		symNames[s.Name] = true
	}
	for _, want := range []string{"Greeter", "FriendlyGreeter", "Add"} {
		if !symNames[want] {
			t.Fatalf("DocumentSymbols missing %q: %+v", want, syms)
		}
	}
	t.Logf("DocumentSymbols: %v -> %d top-level symbol(s)", time.Since(t1), len(syms))

	// 8. InlayHints
	t1 = time.Now()
	hints, err := client.InlayHints(ctx, mainURI, Range{Start: Position{0, 0}, End: Position{12, 0}})
	if err != nil {
		t.Fatalf("InlayHints failed: err=%v", err)
	}
	t.Logf("InlayHints: %v -> %d hint(s)", time.Since(t1), len(hints))

	// 9. WorkspaceSymbols
	t1 = time.Now()
	wsSyms := mgr.WorkspaceSymbols(ctx, "FriendlyGreeter")
	foundFG := false
	for _, s := range wsSyms {
		if strings.Contains(s.Name, "FriendlyGreeter") {
			foundFG = true
			break
		}
	}
	if !foundFG {
		t.Fatalf("WorkspaceSymbols did not find FriendlyGreeter: %+v", wsSyms)
	}
	t.Logf("WorkspaceSymbols: %v -> %d result(s)", time.Since(t1), len(wsSyms))

	// 10. DocumentHighlights
	t1 = time.Now()
	hls, err := client.DocumentHighlights(ctx, calcURI, addDefPos)
	if err != nil || len(hls) == 0 {
		t.Fatalf("DocumentHighlights failed: hls=%+v err=%v", hls, err)
	}
	t.Logf("DocumentHighlights: %v -> %d highlight(s)", time.Since(t1), len(hls))

	// 11. CallHierarchy
	t1 = time.Now()
	chItems, err := client.PrepareCallHierarchy(ctx, calcURI, addDefPos)
	if err != nil || len(chItems) == 0 {
		t.Fatalf("PrepareCallHierarchy failed: items=%+v err=%v", chItems, err)
	}
	inCalls, err := client.IncomingCalls(ctx, chItems[0])
	if err != nil || len(inCalls) == 0 {
		t.Fatalf("IncomingCalls failed: calls=%+v err=%v", inCalls, err)
	}
	t.Logf("CallHierarchy IncomingCalls: %v -> %d caller(s) (%s)", time.Since(t1), len(inCalls), inCalls[0].From.Name)

	// 12. PrepareRename + Rename
	t1 = time.Now()
	prep, err := client.PrepareRename(ctx, calcURI, addDefPos)
	if err != nil || prep == nil {
		t.Fatalf("PrepareRename failed: prep=%+v err=%v", prep, err)
	}
	we, err := client.Rename(ctx, calcURI, addDefPos, "Sum")
	if err != nil || we == nil {
		t.Fatalf("Rename failed: we=%+v err=%v", we, err)
	}
	touchedCount := len(we.Changes)
	if touchedCount == 0 {
		touchedCount = len(we.DocumentChanges)
	}
	if touchedCount < 2 {
		t.Fatalf("Rename expected edits in >=2 files, got: %+v", we)
	}
	t.Logf("PrepareRename + Rename: %v -> %d file edit group(s)", time.Since(t1), touchedCount)

	// 13. Formatting
	t1 = time.Now()
	badFmt := strings.Replace(mainSrc, "sum := calc.Add(1, 2)", "sum:=calc.Add(1,2)", 1)
	if err := mgr.ChangeDocument(mainPath, badFmt, 2); err != nil {
		t.Fatalf("ChangeDocument(badFmt): %v", err)
	}
	edits, err := client.Formatting(ctx, mainURI, FormattingOptions{TabSize: 4, InsertSpaces: false})
	if err != nil || len(edits) == 0 {
		t.Fatalf("Formatting failed: edits=%+v err=%v", edits, err)
	}
	t.Logf("Formatting: %v -> %d edit(s)", time.Since(t1), len(edits))

	// 14. Diagnostics (introduce compile error -> observe diagnostic -> restore -> clear)
	t1 = time.Now()
	broken := strings.Replace(mainSrc, "calc.Add(1, 2)", "calc.Add(1, \"oops\")", 1)
	if err := mgr.ChangeDocument(mainPath, broken, 3); err != nil {
		t.Fatalf("ChangeDocument(broken): %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var diags []Diagnostic
	for time.Now().Before(deadline) {
		diags = mgr.DiagnosticsForFile(mainPath)
		if len(diags) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(diags) == 0 {
		t.Fatal("expected >= 1 diagnostic for type error, got none")
	}
	t.Logf("Diagnostics (error): %v -> %d diag(s), first=%q", time.Since(t1), len(diags), diags[0].Message)

	if err := mgr.ChangeDocument(mainPath, mainSrc, 4); err != nil {
		t.Fatalf("ChangeDocument(restore): %v", err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(mgr.DiagnosticsForFile(mainPath)) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if rem := mgr.DiagnosticsForFile(mainPath); len(rem) != 0 {
		t.Fatalf("expected diagnostics cleared after restore, got: %+v", rem)
	}
	t.Logf("Diagnostics cleared cleanly")
}

func TestLiveGopls_RealWarpGoRepo(t *testing.T) {
	requireLiveGopls(t)

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	ftPath := filepath.Join(repoRoot, "internal", "filetree", "filetree.go")
	data, err := os.ReadFile(ftPath)
	if err != nil {
		t.Fatalf("read %s: %v", ftPath, err)
	}
	text := string(data)

	mgr := NewManager(ManagerOptions{InitTimeout: 45 * time.Second})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.StopAll(ctx)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	t0 := time.Now()
	client, err := mgr.EnsureDocumentOpen(ctx, ftPath, text, 1)
	if err != nil {
		t.Fatalf("EnsureDocumentOpen(filetree.go): %v", err)
	}
	t.Logf("warp-go open + init: %v (state=%s)", time.Since(t0), client.State())

	uri := PathToURI(ftPath)
	pos := posOf(t, text, "Collapse(")

	t1 := time.Now()
	hov, err := client.Hover(ctx, uri, pos)
	if err != nil || hov == nil {
		t.Fatalf("Hover(Collapse) failed: hov=%+v err=%v", hov, err)
	}
	t.Logf("warp-go Hover: %v", time.Since(t1))

	t1 = time.Now()
	defs, err := client.Definition(ctx, uri, pos)
	if err != nil || len(defs) == 0 {
		t.Fatalf("Definition(Collapse) failed: defs=%+v err=%v", defs, err)
	}
	t.Logf("warp-go Definition: %v -> %d target(s)", time.Since(t1), len(defs))

	t1 = time.Now()
	refs, err := client.References(ctx, uri, pos, true)
	if err != nil || len(refs) < 2 {
		t.Fatalf("References(Collapse) failed: refs=%+v err=%v", refs, err)
	}
	t.Logf("warp-go References(Collapse): %v -> %d hit(s)", time.Since(t1), len(refs))

	t1 = time.Now()
	syms, err := client.DocumentSymbols(ctx, uri)
	if err != nil || len(syms) == 0 {
		t.Fatalf("DocumentSymbols(filetree.go) failed: syms=%+v err=%v", syms, err)
	}
	t.Logf("warp-go DocumentSymbols: %v -> %d symbol(s)", time.Since(t1), len(syms))

	t1 = time.Now()
	wsSyms := mgr.WorkspaceSymbols(ctx, "CollapseAll")
	if len(wsSyms) == 0 {
		t.Fatal("WorkspaceSymbols(CollapseAll) returned empty")
	}
	t.Logf("warp-go WorkspaceSymbols(CollapseAll): %v -> %d result(s)", time.Since(t1), len(wsSyms))
}
