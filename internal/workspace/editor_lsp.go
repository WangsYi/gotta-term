package workspace

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/lsp"
	"gotta/internal/project"
	"gotta/internal/settings"
	"gotta/internal/vfs"
)

// lspCapableEditor is the decoupled interface implemented by *editorpane.Pane
// for LSP integration, allowing workspace and editorpane changes to compile
// and test independently while wiring seamlessly once merged.
type lspCapableEditor interface {
	SetLSPManager(m *lsp.Manager)
	SetLSPConfig(enabled, inlayHints, formatOnSave bool)
	SetOnOpenLocation(fn func(path string, line, col int))
	SetOnOpenConfig(fn func(path string))
	SetOnCopyText(fn func(text string))
	GotoDefinition()
	GotoTypeDefinition()
	GotoImplementation()
	FindReferences()
	StartRename()
	OpenCodeActions()
	FormatDocument()
	OpenDocumentSymbols()
	NextDiagnostic()
	PrevDiagnostic()
	RestartLSP()
	InstallLSP()
	ToggleInlayHints()
	ToggleProblemsPanel()
	ToggleOutlinePanel()
}

// demoLSPCapableEditor is the decoupled scene hook interface for injecting
// deterministic LSP status/diagnostics/symbols/references/inlays in demos.
type demoLSPCapableEditor interface {
	ApplyDemoLSPState(status lsp.ServerStatus, diags []lsp.Diagnostic, symbols []lsp.DocumentSymbol, refs []lsp.Location, inlays []lsp.InlayHint)
}

// lspAutoStartEditor is an optional decoupled setter implemented by
// *editorpane.Pane so Settings -> Editor -> Auto-start language servers
// controls lazy server spawning on document open.
type lspAutoStartEditor interface {
	SetLSPAutoStart(autoStart bool)
}

// codeBrowseCapableEditor is the optional decoupled interface implemented by
// *editorpane.Pane for advanced LSP code viewing (navigation history, peek,
// call/type hierarchy, side outline, folding, side-by-side split).
type codeBrowseCapableEditor interface {
	SetOnOpenLocationSide(fn func(fsys vfs.FS, path string, line, col int))
	SetOnOpenWorkspaceSymbols(fn func())
	NavigateBack()
	NavigateForward()
	PeekDefinition()
	ShowCallHierarchy()
	ShowTypeHierarchy()
	ToggleSideOutline()
	OpenActiveToSide()
	FoldAll()
	UnfoldAll()
	FoldImports()
	ToggleWordWrap()
}

type projectTargetsCapableEditor interface {
	SetProjectTargetsProvider(fn func(filePath string) []editorpane.ProjectTargetOption)
	SetOnSelectProjectTarget(fn func(targetPath string))
}

const defaultLSPTOMLTemplate = `# Gotta Language Server (LSP) Configuration
#
# Built-in language servers (C#, Python, Go, Rust) work out of the box once
# their server binary is installed on PATH or in standard tool directories.
# Use this file to customize built-in servers or register additional languages.
# Setting install_cmd enables one-click installation from Settings & Editor.
#
# Restart the language server (or re-open a file) after editing this file.

# --- Example: Add TypeScript / JavaScript ---
# [servers.typescript]
# name = "TypeScript"
# language_ids = ["typescript", "typescriptreact", "javascript", "javascriptreact"]
# extensions = [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"]
# root_markers = ["tsconfig.json", "jsconfig.json", "package.json"]
# command = "typescript-language-server"
# args = ["--stdio"]
# install_hint = "npm i -g typescript-language-server typescript"
# install_cmd = "npm i -g typescript-language-server typescript"
#
# [servers.typescript.settings.typescript.inlayHints]
# includeInlayParameterNameHints = "all"

# --- Example: Add C / C++ (clangd) ---
# [servers.clangd]
# name = "C / C++"
# language_ids = ["c", "cpp"]
# extensions = [".c", ".h", ".cc", ".cpp", ".cxx", ".hpp"]
# root_markers = ["compile_commands.json", "CMakeLists.txt", ".clangd"]
# command = "clangd"
# args = ["--background-index"]
# install_hint = "winget install LLVM.LLVM"
# install_cmd = "winget install LLVM.LLVM"

# --- Example: Override or disable a built-in server ---
# [servers.python]
# command = "basedpyright-langserver"
# args = ["--stdio"]
# disabled = false
`

func (w *Workspace) subscribeLSPManagerLocked(mgr *lsp.Manager) func() {
	if mgr == nil {
		return nil
	}
	var notifyPending atomic.Bool
	return mgr.Subscribe(func() {
		if notifyPending.CompareAndSwap(false, true) {
			w.post(func() {
				notifyPending.Store(false)
				w.changed()
			})
		}
	})
}

// lspManager lazily initializes the workspace's multi-workspace LSP Manager.
func (w *Workspace) lspManager() *lsp.Manager {
	w.lspMu.Lock()
	defer w.lspMu.Unlock()
	if w.lspMgr == nil {
		mgr := lsp.NewManager(lsp.ManagerOptions{})
		w.lspMgr = mgr
		w.lspUnsub = w.subscribeLSPManagerLocked(mgr)
	}
	return w.lspMgr
}

// LSPManager returns the workspace's lazily initialized LSP manager.
func (w *Workspace) LSPManager() *lsp.Manager { return w.lspManager() }

// SetLSPManager replaces the workspace's LSP manager (primarily for tests).
func (w *Workspace) SetLSPManager(m *lsp.Manager) {
	w.lspMu.Lock()
	oldUnsub := w.lspUnsub
	batchCancel := w.lspBatchCancel
	w.lspUnsub = nil
	w.lspBatchCancel = nil
	w.lspBatchRunning = false
	w.lspMgr = m
	w.lspUnsub = w.subscribeLSPManagerLocked(m)
	w.lspMu.Unlock()
	if batchCancel != nil {
		batchCancel()
	}
	if oldUnsub != nil {
		oldUnsub()
	}
}

func (w *Workspace) closeLSPManager() {
	w.lspMu.Lock()
	mgr := w.lspMgr
	unsub := w.lspUnsub
	batchCancel := w.lspBatchCancel
	w.lspMgr = nil
	w.lspUnsub = nil
	w.lspBatchCancel = nil
	w.lspBatchRunning = false
	w.lspMu.Unlock()
	if batchCancel != nil {
		batchCancel()
	}
	if unsub != nil {
		unsub()
	}
	if mgr != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = mgr.StopAll(ctx)
	}
}

// projectManager lazily initializes the workspace's VFS-backed Project Manager.
func (w *Workspace) projectManager() *project.Manager {
	w.projMu.Lock()
	defer w.projMu.Unlock()
	if w.projMgr == nil {
		// Under `go test` without an explicit GOTTA_CONFIG_DIR override, stay
		// strictly in-memory so unit tests never mutate the user's projects.json.
		if flag.Lookup("test.v") != nil && strings.TrimSpace(os.Getenv("GOTTA_CONFIG_DIR")) == "" {
			w.projMgr = project.NewInMemoryManager(nil)
		} else if mgr, err := project.NewDefaultManager(); err == nil {
			w.projMgr = mgr
		} else {
			w.projMgr = project.NewInMemoryManager(nil)
		}
	}
	return w.projMgr
}

// ProjectManager returns the workspace's lazily initialized Project Manager.
func (w *Workspace) ProjectManager() *project.Manager { return w.projectManager() }

// SetProjectManager replaces the workspace's Project Manager (primarily for tests).
func (w *Workspace) SetProjectManager(m *project.Manager) {
	w.projMu.Lock()
	w.projMgr = m
	w.projMu.Unlock()
}

// lspFeatureEnabled temporarily disables all LSP spawning and UI across the
// workspace while keeping internal/lsp and wiring code intact for later.
const lspFeatureEnabled = false

// isLSPOnlyAction reports whether a keymap/palette action requires LSP and
// should be hidden and ignored while lspFeatureEnabled is false.
func isLSPOnlyAction(action string) bool {
	switch action {
	case "editor:goto-definition",
		"editor:peek-definition",
		"editor:goto-type-definition",
		"editor:goto-implementation",
		"editor:find-references",
		"editor:call-hierarchy",
		"editor:type-hierarchy",
		"editor:workspace-symbols",
		"editor:rename-symbol",
		"editor:code-actions",
		"editor:next-diagnostic",
		"editor:prev-diagnostic",
		"editor:toggle-problems",
		"editor:toggle-inlay-hints",
		"editor:restart-lsp",
		"editor:install-lsp",
		"lsp:open-config":
		return true
	default:
		return false
	}
}

// wireEditorLSP attaches LSP manager, live config, and navigation/config/copy
// callbacks to any editor target satisfying lspCapableEditor.
func (w *Workspace) wireEditorLSP(target any, fsysFn func() vfs.FS) {
	le, ok := target.(lspCapableEditor)
	if !ok || le == nil {
		return
	}
	if !lspFeatureEnabled {
		le.SetLSPManager(nil)
		le.SetLSPConfig(false, false, false)
		if as, ok := target.(lspAutoStartEditor); ok && as != nil {
			as.SetLSPAutoStart(false)
		}
		le.SetOnOpenLocation(func(path string, line, col int) {
			var fs vfs.FS
			if fsysFn != nil {
				fs = fsysFn()
			}
			_ = w.OpenPathFS(fs, path, line, col)
		})
		le.SetOnCopyText(func(text string) {
			w.writeClip(text)
			w.say(i18n.T("gotta.copymode.copied"))
		})
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.SetOnOpenLocationSide(func(fsys vfs.FS, path string, line, col int) {
				if fsys == nil && fsysFn != nil {
					fsys = fsysFn()
				}
				_ = w.OpenPathToSideFS(fsys, path, line, col)
			})
			cb.SetOnOpenWorkspaceSymbols(nil)
		}
		if pt, ok := target.(projectTargetsCapableEditor); ok && pt != nil {
			pt.SetProjectTargetsProvider(nil)
			pt.SetOnSelectProjectTarget(nil)
		}
		return
	}
	le.SetLSPManager(w.lspManager())
	v := settings.Current().Values()
	le.SetLSPConfig(v.LSPEnabled, v.LSPInlayHints, v.LSPFormatOnSave)
	if as, ok := target.(lspAutoStartEditor); ok && as != nil {
		as.SetLSPAutoStart(v.LSPAutoStart)
	}
	le.SetOnOpenLocation(func(path string, line, col int) {
		var fs vfs.FS
		if fsysFn != nil {
			fs = fsysFn()
		}
		_ = w.OpenPathFS(fs, path, line, col)
	})
	le.SetOnOpenConfig(func(path string) {
		w.OpenLSPConfigPath(path)
	})
	le.SetOnCopyText(func(text string) {
		w.writeClip(text)
		w.say(i18n.T("gotta.copymode.copied"))
	})
	if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
		cb.SetOnOpenLocationSide(func(fsys vfs.FS, path string, line, col int) {
			if fsys == nil && fsysFn != nil {
				fsys = fsysFn()
			}
			_ = w.OpenPathToSideFS(fsys, path, line, col)
		})
		cb.SetOnOpenWorkspaceSymbols(func() {
			w.OpenWorkspaceSymbolsPalette()
		})
	}
	if pt, ok := target.(projectTargetsCapableEditor); ok && pt != nil {
		pt.SetProjectTargetsProvider(func(filePath string) []editorpane.ProjectTargetOption {
			return w.projectTargetOptionsForFile(filePath)
		})
		pt.SetOnSelectProjectTarget(func(targetPath string) {
			w.selectProjectTargetByAbsPath(targetPath)
		})
	}
}

func (w *Workspace) projectTargetOptionsForFile(filePath string) []editorpane.ProjectTargetOption {
	if filePath == "" {
		return nil
	}
	proj, ok := w.projectManager().FindByPath(project.TargetLocal, filePath)
	if !ok || proj == nil {
		proj = w.ActiveProject()
	}
	if proj == nil || proj.TargetID != project.TargetLocal || proj.Kind != project.KindCSharp {
		return nil
	}
	activeNorm := ""
	if lspSt, has := w.projectTargetLSPState(proj); has && lspSt.ActiveTarget != "" {
		activeNorm = lsp.NormalizePath(lspSt.ActiveTarget)
	} else if proj.SolutionFile != "" {
		activeNorm = lsp.NormalizePath(joinProjectPath(vfs.Local, proj.RootPath, proj.SolutionFile))
	}
	var out []editorpane.ProjectTargetOption
	for _, solRel := range proj.Solutions {
		abs := joinProjectPath(vfs.Local, proj.RootPath, solRel)
		out = append(out, editorpane.ProjectTargetOption{
			Path:    abs,
			RelPath: solRel,
			Label:   filepath.Base(solRel),
			Kind:    "solution",
			Active:  activeNorm != "" && lsp.NormalizePath(abs) == activeNorm,
		})
	}
	for _, sp := range proj.SubProjects {
		if sp.Kind != project.SubProjectCSProj {
			continue
		}
		abs := joinProjectPath(vfs.Local, proj.RootPath, sp.Path)
		lbl := sp.Name
		if sp.TargetFramework != "" {
			lbl += " · " + sp.TargetFramework
		}
		out = append(out, editorpane.ProjectTargetOption{
			Path:    abs,
			RelPath: sp.Path,
			Label:   lbl,
			Kind:    "project",
			Active:  activeNorm != "" && lsp.NormalizePath(abs) == activeNorm,
		})
	}
	return out
}

func (w *Workspace) selectProjectTargetByAbsPath(absTarget string) {
	absTarget = strings.TrimSpace(absTarget)
	if absTarget == "" {
		return
	}
	if proj, ok := w.projectManager().FindByPath(project.TargetLocal, absTarget); ok && proj != nil {
		rel := strings.ReplaceAll(relPathFS(vfs.Local, proj.RootPath, absTarget), `\`, "/")
		w.LoadProjectTarget(w.explorer, proj, rel)
		return
	}
	root := filepath.Dir(absTarget)
	if w.explorer != nil && w.explorer.root != "" {
		if rel, err := filepath.Rel(w.explorer.root, absTarget); err == nil && !strings.HasPrefix(rel, "..") {
			root = w.explorer.root
		}
	}
	w.LoadLocalCSharpTarget(root, absTarget)
}

// LoadLocalCSharpTarget binds an arbitrary local .sln/.slnx/.csproj directly
// into the workspace's C# LSP manager without requiring a prior project entry.
func (w *Workspace) LoadLocalCSharpTarget(rootPath, absTarget string) {
	if absTarget == "" {
		return
	}
	if rootPath == "" {
		rootPath = filepath.Dir(absTarget)
	}
	base := filepath.Base(absTarget)
	w.say(i18n.T("gotta.project.loading_target", base))
	lspMgr := w.lspManager()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		err := lspMgr.SetWorkspaceTarget(ctx, rootPath, "csharp", absTarget)
		w.post(func() {
			if err != nil {
				w.say(i18n.T("gotta.project.load_target_failed", base, err.Error()))
			} else {
				w.say(i18n.T("gotta.project.loaded_target", base))
			}
			w.changed()
		})
	}()
}

// syncEditorLSPConfig pushes current LSP settings to target each frame.
func (w *Workspace) syncEditorLSPConfig(target any, v settings.Values) {
	if !lspFeatureEnabled {
		if le, ok := target.(lspCapableEditor); ok && le != nil {
			le.SetLSPConfig(false, false, false)
		}
		if as, ok := target.(lspAutoStartEditor); ok && as != nil {
			as.SetLSPAutoStart(false)
		}
		return
	}
	if le, ok := target.(lspCapableEditor); ok && le != nil {
		le.SetLSPConfig(v.LSPEnabled, v.LSPInlayHints, v.LSPFormatOnSave)
	}
	if as, ok := target.(lspAutoStartEditor); ok && as != nil {
		as.SetLSPAutoStart(v.LSPAutoStart)
	}
}

// runEditorLSPAction dispatches an `editor:*` LSP action to target.
// Returns true if the action was recognized as an LSP editor action.
func (w *Workspace) runEditorLSPAction(target any, action string) bool {
	if !lspFeatureEnabled && isLSPOnlyAction(action) {
		return true
	}
	le, ok := target.(lspCapableEditor)
	switch action {
	case "editor:goto-definition":
		if ok && le != nil {
			le.GotoDefinition()
		}
		return true
	case "editor:goto-type-definition":
		if ok && le != nil {
			le.GotoTypeDefinition()
		}
		return true
	case "editor:goto-implementation":
		if ok && le != nil {
			le.GotoImplementation()
		}
		return true
	case "editor:find-references":
		if ok && le != nil {
			le.FindReferences()
		}
		return true
	case "editor:rename-symbol":
		if ok && le != nil {
			le.StartRename()
		}
		return true
	case "editor:code-actions":
		if ok && le != nil {
			le.OpenCodeActions()
		}
		return true
	case "editor:format":
		if ok && le != nil {
			le.FormatDocument()
		}
		return true
	case "editor:document-symbols":
		if ok && le != nil {
			le.OpenDocumentSymbols()
		}
		return true
	case "editor:next-diagnostic":
		if ok && le != nil {
			le.NextDiagnostic()
		}
		return true
	case "editor:prev-diagnostic":
		if ok && le != nil {
			le.PrevDiagnostic()
		}
		return true
	case "editor:toggle-problems":
		if ok && le != nil {
			le.ToggleProblemsPanel()
		}
		return true
	case "editor:toggle-outline":
		if ok && le != nil {
			le.ToggleOutlinePanel()
		}
		return true
	case "editor:toggle-inlay-hints":
		settings.Current().Set(func(v *settings.Values) {
			v.LSPInlayHints = !v.LSPInlayHints
		})
		if ok && le != nil {
			le.ToggleInlayHints()
		}
		return true
	case "editor:restart-lsp":
		if ok && le != nil {
			le.RestartLSP()
		}
		return true
	case "editor:install-lsp":
		if ok && le != nil {
			le.InstallLSP()
		}
		return true
	case "editor:workspace-symbols":
		w.OpenWorkspaceSymbolsPalette()
		return true
	case "editor:navigate-back":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.NavigateBack()
		}
		return true
	case "editor:navigate-forward":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.NavigateForward()
		}
		return true
	case "editor:peek-definition":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.PeekDefinition()
		}
		return true
	case "editor:call-hierarchy":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.ShowCallHierarchy()
		}
		return true
	case "editor:type-hierarchy":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.ShowTypeHierarchy()
		}
		return true
	case "editor:toggle-side-outline":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.ToggleSideOutline()
		}
		return true
	case "editor:split-right":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.OpenActiveToSide()
		}
		return true
	case "editor:fold-all":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.FoldAll()
		}
		return true
	case "editor:unfold-all":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.UnfoldAll()
		}
		return true
	case "editor:fold-imports":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.FoldImports()
		}
		return true
	case "editor:toggle-word-wrap":
		if cb, ok := target.(codeBrowseCapableEditor); ok && cb != nil {
			cb.ToggleWordWrap()
		}
		return true
	default:
		return false
	}
}

// OpenLSPConfig opens Gotta's user lsp.toml in the editor, creating a commented
// starter template if the file does not exist yet.
func (w *Workspace) OpenLSPConfig() {
	p, err := lsp.ConfigPath()
	if err != nil {
		w.say(err.Error())
		return
	}
	w.OpenLSPConfigPath(p)
}

// OpenLSPConfigPath ensures path exists (creating a commented template when
// absent) and opens it in Gotta's code editor.
func (w *Workspace) OpenLSPConfigPath(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		p, err := lsp.ConfigPath()
		if err != nil {
			w.say(err.Error())
			return
		}
		path = p
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr != nil {
			w.say(mkErr.Error())
			return
		}
		if wrErr := os.WriteFile(path, []byte(defaultLSPTOMLTemplate), 0o644); wrErr != nil {
			w.say(wrErr.Error())
			return
		}
	}
	w.settingsOpen = false
	_ = w.OpenPath(path, 1, 1)
}

// ReloadLSPUserConfig reloads lsp.toml overrides into the active LSP registry.
func (w *Workspace) ReloadLSPUserConfig() {
	mgr := w.lspManager()
	if cfg, err := lsp.LoadUserConfig(); err == nil && cfg != nil {
		cfg.ApplyToRegistry(mgr.Registry())
	}
}

// RestartLSPServer restarts all active instances of serverID (or starts/restarts
// it for the current workspace root) off the UI thread.
func (w *Workspace) RestartLSPServer(serverID string) {
	mgr := w.lspManager()
	spec, ok := mgr.Registry().Get(serverID)
	name := serverID
	if ok && spec.Name != "" {
		name = spec.Name
	}
	var roots []string
	seen := map[string]bool{}
	for _, st := range mgr.Statuses() {
		if st.ServerID == serverID && st.RootPath != "" && !seen[st.RootPath] {
			seen[st.RootPath] = true
			roots = append(roots, st.RootPath)
		}
	}
	if len(roots) == 0 {
		if root := w.focusedCWD(); root != "" {
			roots = append(roots, root)
		}
	}
	w.say(i18n.T("gotta.lsp.restarting", name))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var firstErr error
		for _, r := range roots {
			if err := mgr.RestartServer(ctx, r, serverID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		w.post(func() {
			if firstErr != nil {
				w.say(i18n.T("gotta.lsp.restart_failed", name, firstErr.Error()))
			} else {
				w.say(i18n.T("gotta.lsp.restarted", name))
			}
			w.changed()
		})
	}()
}

func (w *Workspace) lspBatchInstalling() bool {
	if w == nil {
		return false
	}
	w.lspMu.Lock()
	defer w.lspMu.Unlock()
	return w.lspBatchRunning
}

// InstallLSPServer runs one-click installation for serverID off the UI thread,
// streaming throttled progress updates via w.post and asynchronously re-probing
// Settings' server table upon completion.
func (w *Workspace) InstallLSPServer(serverID string) {
	if w == nil || strings.TrimSpace(serverID) == "" {
		return
	}
	mgr := w.lspManager()
	if mgr.InstallStatus(serverID).State == lsp.InstallRunning {
		return
	}
	spec, ok := mgr.Registry().Get(serverID)
	name := serverID
	if ok && spec.Name != "" {
		name = spec.Name
	}
	w.say(i18n.T("gotta.lsp.install_started", name))
	w.changed()

	go func() {
		var lastPost time.Time
		var lastPct = -2
		var lastStep string
		var postPending atomic.Bool
		onProgress := func(prog lsp.InstallProgress) {
			now := time.Now()
			if prog.State == lsp.InstallRunning && prog.Percent == lastPct && prog.Step == lastStep && now.Sub(lastPost) < 60*time.Millisecond {
				return
			}
			lastPost = now
			lastPct = prog.Percent
			lastStep = prog.Step
			if postPending.CompareAndSwap(false, true) {
				w.post(func() {
					postPending.Store(false)
					w.changed()
				})
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		prog, err := mgr.InstallServer(ctx, serverID, onProgress)
		w.post(func() {
			if err != nil {
				if errors.Is(err, context.Canceled) {
					w.say(i18n.T("gotta.lsp.install_cancelled"))
				} else if !errors.Is(err, lsp.ErrInstallInProgress) {
					w.say(i18n.T("gotta.lsp.install_failed_msg", name, err.Error()))
				}
			} else {
				w.say(i18n.T("gotta.lsp.install_done", name))
				w.applyInstalledServerToSettings(mgr, spec, prog)
			}
			if w.settingsPane != nil {
				w.settingsPane.probeLSPServers(true)
			}
			w.changed()
		})
	}()
}

// CancelInstallLSPServer cancels any in-flight installation for serverID.
func (w *Workspace) CancelInstallLSPServer(serverID string) {
	if w == nil || strings.TrimSpace(serverID) == "" {
		return
	}
	w.lspManager().CancelInstall(serverID)
	w.changed()
}

// InstallMissingLSPServers sequentially installs the requested missing
// installable servers off the UI thread, updating progress cleanly via w.post.
func (w *Workspace) InstallMissingLSPServers(serverIDs []string) {
	if w == nil || len(serverIDs) == 0 {
		return
	}
	mgr := w.lspManager()
	var ids []string
	seen := make(map[string]bool, len(serverIDs))
	for _, id := range serverIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if mgr.InstallStatus(id).State == lsp.InstallRunning {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}

	w.lspMu.Lock()
	if w.lspBatchRunning {
		w.lspMu.Unlock()
		return
	}
	batchCtx, cancel := context.WithCancel(context.Background())
	w.lspBatchRunning = true
	w.lspBatchCancel = cancel
	w.lspMu.Unlock()

	w.say(i18n.T("gotta.lsp.install_all_started", len(ids)))
	w.changed()

	go func() {
		defer func() {
			cancel()
			w.lspMu.Lock()
			w.lspBatchRunning = false
			w.lspBatchCancel = nil
			w.lspMu.Unlock()
			w.post(func() {
				if w.settingsPane != nil {
					w.settingsPane.probeLSPServers(true)
				}
				w.changed()
			})
		}()

		installed := 0
		for _, id := range ids {
			if batchCtx.Err() != nil {
				break
			}
			if mgr.InstallStatus(id).State == lsp.InstallRunning {
				continue
			}
			var lastPost time.Time
			var lastPct = -2
			var lastStep string
			var postPending atomic.Bool
			onProgress := func(prog lsp.InstallProgress) {
				now := time.Now()
				if prog.State == lsp.InstallRunning && prog.Percent == lastPct && prog.Step == lastStep && now.Sub(lastPost) < 60*time.Millisecond {
					return
				}
				lastPost = now
				lastPct = prog.Percent
				lastStep = prog.Step
				if postPending.CompareAndSwap(false, true) {
					w.post(func() {
						postPending.Store(false)
						w.changed()
					})
				}
			}
			itemCtx, itemCancel := context.WithTimeout(batchCtx, 10*time.Minute)
			prog, err := mgr.InstallServer(itemCtx, id, onProgress)
			itemCancel()
			if err == nil {
				installed++
				spec, _ := mgr.Registry().Get(id)
				progCopy := prog.Clone()
				w.post(func() {
					w.applyInstalledServerToSettings(mgr, spec, progCopy)
					w.changed()
				})
			}
		}

		w.post(func() {
			if installed == len(ids) {
				w.say(i18n.T("gotta.lsp.install_all_done"))
			} else {
				w.say(i18n.T("gotta.lsp.install_all_partial", installed, len(ids)))
			}
			w.changed()
		})
	}()
}

func (w *Workspace) applyInstalledServerToSettings(mgr *lsp.Manager, spec lsp.ServerSpec, prog lsp.InstallProgress) {
	if w.settingsPane == nil || (w.settingsPane.lspProbedMgr != nil && w.settingsPane.lspProbedMgr != mgr) {
		return
	}
	if w.settingsPane.lspDetected == nil {
		w.settingsPane.lspDetected = make(map[string]lsp.DetectedServer)
	}
	det := w.settingsPane.lspDetected[prog.ServerID]
	if spec.ID != "" {
		det.Spec = spec
	}
	det.Found = true
	if prog.ResolvedPath != "" {
		det.Command = prog.ResolvedPath
	}
	cp := prog.Clone()
	det.InstallProgress = &cp
	w.settingsPane.lspDetected[prog.ServerID] = det
}

// OpenEditorLSPDemo opens a deterministic sample Go file in the code editor and
// injects rich LSP status, diagnostics, symbols, references, and inlay hints
// (when the editor pane supports ApplyDemoLSPState).
func (w *Workspace) OpenEditorLSPDemo() error {
	dir := filepath.Join(os.TempDir(), "gotta-lsp-demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module demo\n\ngo 1.24\n"), 0o644)
	samplePath := filepath.Join(dir, "order_service.go")
	sampleCode := `package demo

import "fmt"

type Order struct {
	ID    string
	Total float64
}

func FormatOrder(order Order, currency string) string {
	unusedNote := "draft"
	return fmt.Sprintf("%s: %s %.2f", order.ID, currency, order.Total)
}

func Process(id string) string {
	ord := Order{ID: id, Total: 42.50}
	return FormatOrder(ord, "USD")
}
`
	if err := os.WriteFile(samplePath, []byte(sampleCode), 0o644); err != nil {
		return err
	}
	if err := w.OpenPath(samplePath, 11, 2); err != nil {
		return err
	}
	uri := lsp.PathToURI(samplePath)
	status := lsp.ServerStatus{
		RootPath:   dir,
		ServerID:   "go",
		ServerName: "gopls",
		State:      lsp.StateReady,
		Message:    "Ready",
	}
	diags := []lsp.Diagnostic{
		{
			Range: lsp.Range{
				Start: lsp.Position{Line: 10, Character: 1},
				End:   lsp.Position{Line: 10, Character: 11},
			},
			Severity: lsp.SeverityError,
			Code:     "UnusedVar",
			Source:   "compiler",
			Message:  "unusedNote declared and not used",
		},
		{
			Range: lsp.Range{
				Start: lsp.Position{Line: 14, Character: 5},
				End:   lsp.Position{Line: 14, Character: 12},
			},
			Severity: lsp.SeverityWarning,
			Code:     "ST1000",
			Source:   "staticcheck",
			Message:  "exported function Process should have doc comment",
		},
	}
	symbols := []lsp.DocumentSymbol{
		{
			Name:   "Order",
			Detail: "struct",
			Kind:   lsp.SymbolStruct,
			Range:  lsp.Range{Start: lsp.Position{Line: 4, Character: 0}, End: lsp.Position{Line: 7, Character: 1}},
			SelectionRange: lsp.Range{
				Start: lsp.Position{Line: 4, Character: 5},
				End:   lsp.Position{Line: 4, Character: 10},
			},
		},
		{
			Name:   "FormatOrder",
			Detail: "(order Order, currency string) string",
			Kind:   lsp.SymbolFunction,
			Range:  lsp.Range{Start: lsp.Position{Line: 9, Character: 0}, End: lsp.Position{Line: 12, Character: 1}},
			SelectionRange: lsp.Range{
				Start: lsp.Position{Line: 9, Character: 5},
				End:   lsp.Position{Line: 9, Character: 16},
			},
		},
		{
			Name:   "Process",
			Detail: "(id string) string",
			Kind:   lsp.SymbolFunction,
			Range:  lsp.Range{Start: lsp.Position{Line: 14, Character: 0}, End: lsp.Position{Line: 17, Character: 1}},
			SelectionRange: lsp.Range{
				Start: lsp.Position{Line: 14, Character: 5},
				End:   lsp.Position{Line: 14, Character: 12},
			},
		},
	}
	refs := []lsp.Location{
		{
			URI: uri,
			Range: lsp.Range{
				Start: lsp.Position{Line: 9, Character: 5},
				End:   lsp.Position{Line: 9, Character: 16},
			},
		},
		{
			URI: uri,
			Range: lsp.Range{
				Start: lsp.Position{Line: 16, Character: 8},
				End:   lsp.Position{Line: 16, Character: 19},
			},
		},
	}
	inlays := []lsp.InlayHint{
		{
			Position: lsp.Position{Line: 16, Character: 20},
			Label:    "order:",
			Kind:     2,
		},
		{
			Position: lsp.Position{Line: 16, Character: 25},
			Label:    "currency:",
			Kind:     2,
		},
	}
	if ep := w.findEditorPane(); ep != nil {
		if de, ok := any(ep).(demoLSPCapableEditor); ok {
			de.ApplyDemoLSPState(status, diags, symbols, refs, inlays)
		}
		if le, ok := any(ep).(lspCapableEditor); ok {
			le.ToggleProblemsPanel()
		}
	}
	w.changed()
	return nil
}

func (w *Workspace) findEditorPane() *editorpane.Pane {
	if ep := w.focusedEditor(); ep != nil {
		return ep
	}
	if t := w.ActiveTab(); t != nil {
		if _, ep := t.editorLeaf(); ep != nil {
			return ep
		}
	}
	for _, d := range w.detached {
		if !d.docked && !d.exited && d.pane != nil {
			return d.pane
		}
	}
	return nil
}
