package workspace

import (
	"testing"

	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func TestProjectSessionFlatAndGroupedByMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Add projects across local and SSH.
	w.AddProject("local", `E:\work\demo-local`)
	w.AddProject("ssh:dgx-head", `/home/wangs/demo-remote`)

	localPane := &fakePane{title: "win-shell", cwd: `E:\work\demo-local`}
	w.Tabs[0].Root = &PaneNode{Leaf: localPane}
	w.Tabs[0].Focused = w.Tabs[0].Root
	w.Tabs[0].Rename = "Win Shell"

	remoteTab := w.pushTabIn(&fakePane{title: "remote-pi", cwd: `/home/wangs/demo-remote`}, "Remote Pi", w.curSpaceKey())
	remoteTab.Focused.DaemonHost = "dgx-head"

	// 1. Default flat mode: Project -> Session (remote project shows @dgx-head badge, no "Local" group header).
	settings.Current().Set(func(v *settings.Values) { v.SidebarGroupByMachine = false })
	tt := frameOutline(w)
	tt.Frame()

	for _, want := range []string{"demo-local", "demo-remote", "@dgx-head", "Win Shell", "Remote Pi"} {
		if !tt.HasText(want) {
			t.Fatalf("flat sidebar missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(i18n.T("gotta.sidebar.machine_local")) {
		t.Fatalf("flat mode should not show %q machine group header: %v", i18n.T("gotta.sidebar.machine_local"), tt.Texts())
	}

	// 2. Toggle to grouped-by-machine mode: Machine -> Project -> Session.
	settings.Current().Set(func(v *settings.Values) { v.SidebarGroupByMachine = true })
	tt.Frame()

	_, projects := w.sidebarProjects("")
	groups := w.groupProjectsByMachine(projects)
	if len(groups) != 2 || groups[0].targetID != "local" || groups[1].targetID != "ssh:dgx-head" {
		t.Fatalf("unexpected machine groups order: %+v", groups)
	}
	for _, want := range []string{i18n.T("gotta.sidebar.machine_local"), "@dgx-head", "demo-local", "demo-remote", "Win Shell", "Remote Pi"} {
		if !tt.HasText(want) {
			t.Fatalf("grouped sidebar missing %q: %v", want, tt.Texts())
		}
	}

	// Quick agents menu helper always returns terminal-compatible presets.
	if agents := w.projectQuickAgents("local"); len(agents) == 0 {
		t.Fatal("expected non-empty projectQuickAgents for local target")
	}

	// OpenProjectInGit opens the right inspector drawer directly on Git.
	w.OpenProjectInGit("local", `E:\work\demo-local`)
	tt.Frame()
	if !w.rightOpen || w.rightPage != rightGit {
		t.Fatalf("OpenProjectInGit: rightOpen=%v rightPage=%d, want true/%d", w.rightOpen, w.rightPage, rightGit)
	}
}
