package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

func TestQuickLaunchFolderPickerSingleClickDrillDownHistoryAndCommit(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(alpha, "beta")
	gamma := filepath.Join(beta, "gamma")
	other := filepath.Join(root, "other")
	for _, d := range []string{gamma, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	w.OpenNewSessionBrowse("local")
	ql := w.quickLaunch
	if ql == nil || ql.picker == nil {
		t.Fatal("expected quickLaunch browse picker initialized")
	}
	sel := w.quickLaunchTarget("local")
	ql.picker.navigateDir(sel, root, false)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	waitDir := func(wantDir, wantChild string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w.drainWork()
			tt.Frame()
			if strings.EqualFold(filepath.Clean(ql.picker.browseDir), filepath.Clean(wantDir)) &&
				!ql.picker.browseLoading &&
				(wantChild == "" || tt.HasText(wantChild)) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for dir=%q child=%q; got dir=%q loading=%v texts=%v",
			wantDir, wantChild, ql.picker.browseDir, ql.picker.browseLoading, tt.Texts())
	}

	waitDir(root, "alpha")

	// 1. Right-clicking a folder opens the file-manager context menu WITHOUT entering it.
	if err := tt.RightClick("other"); err != nil {
		t.Fatalf("right-click 'other': %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.newsession.browse_open_dir"),
		i18n.T("gotta.newsession.browse_mkdir_sub"),
		i18n.T("gotta.newsession.browse_rename"),
		i18n.T("gotta.newsession.browse_delete"),
		i18n.T("gotta.newsession.browse_copy_path"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("right-click menu missing %q; texts=%v", want, tt.Texts())
		}
	}
	if !strings.EqualFold(filepath.Clean(ql.picker.browseDir), filepath.Clean(root)) {
		t.Fatalf("right-click should not navigate into 'other': dir=%q", ql.picker.browseDir)
	}
	// Dismiss context menu cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 2. Single-click 'alpha' -> immediately enters root/alpha and lists 'beta'.
	if err := tt.Click("alpha"); err != nil {
		t.Fatalf("single-click 'alpha': %v", err)
	}
	waitDir(alpha, "beta")

	// 3. Single-click 'beta' -> immediately enters root/alpha/beta and lists 'gamma'.
	if err := tt.Click("beta"); err != nil {
		t.Fatalf("single-click 'beta': %v", err)
	}
	waitDir(beta, "gamma")

	// 4. Back button steps back to root/alpha; Forward returns to root/alpha/beta; Up goes to root/alpha.
	if err := tt.Click(i18n.T("gotta.newsession.browse_back")); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	waitDir(alpha, "beta")

	if err := tt.Click(i18n.T("gotta.newsession.browse_forward")); err != nil {
		t.Fatalf("click Forward: %v", err)
	}
	waitDir(beta, "gamma")

	if err := tt.Click(i18n.T("gotta.newsession.browse_up")); err != nil {
		t.Fatalf("click Up: %v", err)
	}
	waitDir(alpha, "beta")

	// Re-enter beta via single-click, then click bottom "Select Folder" CTA to commit.
	if err := tt.Click("beta"); err != nil {
		t.Fatalf("re-enter 'beta': %v", err)
	}
	waitDir(beta, "gamma")

	if err := tt.Click(i18n.T("gotta.quicklaunch.select_folder")); err != nil {
		t.Fatalf("click Select Folder: %v", err)
	}
	tt.Frame()
	if !ql.open || ql.mode != quickLaunchModeLaunch {
		t.Fatalf("expected modal back in launch mode after Select Folder, open=%v mode=%q", ql.open, ql.mode)
	}
	if !strings.EqualFold(filepath.Clean(ql.cwd), filepath.Clean(beta)) {
		t.Fatalf("committed cwd = %q, want %q", ql.cwd, beta)
	}
}

func TestOpenDirPickerForSceneInvalidatesInFlightAsyncLoad(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	started := make(chan struct{})
	release := make(chan struct{})
	ns := NewNewSessionPane(w, "ssh:dgx-head", "/home/wangs")
	ns.browseReadDir = func(targetID, dir string) (string, []string, error) {
		close(started)
		<-release
		return "/home/wangs/stale", []string{"stale-entry"}, nil
	}

	sel := envTarget{ID: "ssh:dgx-head", Name: "dgx-head"}
	ns.loadDirEntries(sel, "/home/wangs/stale")
	<-started

	// OpenDirPickerForScene must bump browseSeq so the in-flight async result
	// from loadDirEntries is discarded when it finishes.
	ns.OpenDirPickerForScene("/home/wangs/workspace", []string{"fresh-a", "fresh-b"}, "")
	close(release)

	time.Sleep(50 * time.Millisecond)
	w.drainWork()

	if ns.browseDir != "/home/wangs/workspace" {
		t.Fatalf("stale async load overwrote browseDir: got %q, want /home/wangs/workspace", ns.browseDir)
	}
	if len(ns.browseEntries) != 2 || ns.browseEntries[0] != "fresh-a" || ns.browseEntries[1] != "fresh-b" {
		t.Fatalf("stale async load overwrote browseEntries: got %v", ns.browseEntries)
	}
}
