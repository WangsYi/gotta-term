package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/updater"
)

func TestSessionClickDoesNotReorderProjects(t *testing.T) {
	testStore(t)
	w := realWS(t)

	projOld := filepath.Join(t.TempDir(), "alpha-old")
	projNew := filepath.Join(t.TempDir(), "zeta-new")
	_ = os.MkdirAll(projOld, 0o755)
	_ = os.MkdirAll(projNew, 0o755)

	tOld := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	tNew := time.Now().Add(-10 * time.Minute).Truncate(time.Second)

	oldSess1 := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "OldOne",
		TargetID:  "local",
		Cwd:       projOld,
		SessionID: "sess-old-1",
		State:     agentproto.StateIdle,
		StartedAt: tOld,
	})
	oldSess2 := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "OldTwo",
		TargetID:  "local",
		Cwd:       projOld,
		SessionID: "sess-old-2",
		State:     agentproto.StateIdle,
		StartedAt: tOld,
	})
	newSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "claude",
		AgentName: "NewOne",
		TargetID:  "local",
		Cwd:       projNew,
		SessionID: "sess-new-1",
		State:     agentproto.StateIdle,
		StartedAt: tNew,
	})

	w.Tabs = nil
	w.Active = -1
	w.pushTabIn(NewAgentSessionPane(w, oldSess1, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: projOld, Label: "OldOne"}), "OldOne", w.curSpaceKey())
	w.pushTabIn(NewAgentSessionPane(w, oldSess2, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: projOld, Label: "OldTwo"}), "OldTwo", w.curSpaceKey())
	w.pushTabIn(NewAgentSessionPane(w, newSess, LaunchAgentRequest{AgentID: "claude", TargetID: "local", Cwd: projNew, Label: "NewOne"}), "NewOne", w.curSpaceKey())

	oldKey := projectKey("local", w.canonicalProjectDir("local", projOld))
	newKey := projectKey("local", w.canonicalProjectDir("local", projNew))
	w.projectUpdatedAt = map[string]time.Time{
		oldKey: tOld,
		newKey: tNew,
	}

	// Sanity check initial order.
	_, before := w.sidebarProjects("")
	if len(before) != 2 || before[0].name != "zeta-new" || before[1].name != "alpha-old" {
		t.Fatalf("initial order mismatch: %+v", before)
	}

	// Clicking/activating sessions in alpha-old must NOT bump its timestamp or reorder projects/sessions.
	w.Activate(0)
	w.Activate(1)
	w.Activate(0)

	if !w.projectUpdatedAt[oldKey].Equal(tOld) {
		t.Fatalf("Activate mutated alpha-old projectUpdatedAt: got %v, want %v", w.projectUpdatedAt[oldKey], tOld)
	}
	if !w.projectUpdatedAt[newKey].Equal(tNew) {
		t.Fatalf("Activate mutated zeta-new projectUpdatedAt: got %v, want %v", w.projectUpdatedAt[newKey], tNew)
	}

	_, after := w.sidebarProjects("")
	if len(after) != 2 || after[0].name != "zeta-new" || after[1].name != "alpha-old" {
		t.Fatalf("project order changed after Activate: got [%s, %s]", after[0].name, after[1].name)
	}
	if len(after[1].sessions) != 2 || after[1].sessions[0].title != "OldOne" || after[1].sessions[1].title != "OldTwo" {
		t.Fatalf("session order changed inside alpha-old: %+v", after[1].sessions)
	}
}

func testFakeUpdateAvailable(t *testing.T) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.2.0",
				"body":     "Changelog",
				"html_url": srv.URL + "/tag/v0.2.0",
				"assets": []map[string]any{
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/sums"},
					{"name": "gotta.exe", "size": 4, "browser_download_url": srv.URL + "/gotta.exe"},
				},
			})
		case "/sums":
			_, _ = w.Write([]byte("0000000000000000000000000000000000000000000000000000000000000000  gotta.exe\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	fakeExe := filepath.Join(t.TempDir(), "gotta.exe")
	_ = os.WriteFile(fakeExe, []byte("old"), 0o755)
	mgr := updater.NewManager(updater.ManagerConfig{
		Client: &updater.Client{
			Repo:                  "WangsYi/gotta-term",
			APIBase:               srv.URL,
			WebBase:               srv.URL,
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		CurrentVersion: func() string { return "0.1.5" },
		ExePath:        func() (string, error) { return fakeExe, nil },
		DetectMode:     func(string) updater.InstallMode { return updater.ModePortable },
	})
	mgr.SetSkippedHooks(
		func() string { return settings.Current().Values().SkippedUpdateVersion },
		func(v string) { settings.Current().Set(func(s *settings.Values) { s.SkippedUpdateVersion = v }) },
	)
	prev := updater.SetDefault(mgr)
	t.Cleanup(func() { updater.SetDefault(prev) })

	mgr.Check(true)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Snapshot().Status == updater.StatusAvailable {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("updater did not reach available state: %v", mgr.Snapshot().Status)
}

func TestTopBarControlsNeverOverlapCaptionOrEachOther(t *testing.T) {
	testStore(t)
	defer settings.Current().Set(func(v *settings.Values) {
		v.UIZoom = 1
		v.UITextScale = settings.Default().UITextScale
	})
	const captionRight = float32(138)

	cases := []struct {
		winW        float32
		explorer    bool
		updateBadge bool
		wantFold    bool
	}{
		{winW: 640, explorer: false, updateBadge: false, wantFold: true},
		{winW: 640, explorer: false, updateBadge: true, wantFold: true},
		{winW: 720, explorer: false, updateBadge: false, wantFold: true},
		{winW: 800, explorer: true, updateBadge: false, wantFold: true},
		{winW: 800, explorer: true, updateBadge: true, wantFold: true},
		{winW: 960, explorer: true, updateBadge: true, wantFold: true},
		{winW: 1280, explorer: true, updateBadge: false, wantFold: false},
		{winW: 1280, explorer: false, updateBadge: true, wantFold: false},
	}

	for _, tc := range cases {
		name := fmt.Sprintf("w%d_exp%v_upd%v", int(tc.winW), tc.explorer, tc.updateBadge)
		t.Run(name, func(t *testing.T) {
			if tc.updateBadge {
				testFakeUpdateAvailable(t)
			}
			w := realWS(t)
			w.explorerOpen = tc.explorer
			if tc.explorer {
				e := w.explorerFor()
				e.width = 24
				e.frac = 1
				e.seen = true
			}
			for len(w.Tabs) < 12 {
				if err := w.AddTab(""); err != nil {
					t.Fatal(err)
				}
			}

			tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, int(tc.winW), 600)
			tt.SetTitleBar(ui.TitleBar{Height: TabBarHeight, Right: captionRight})
			tt.Frame()
			tt.Frame()
			tt.Frame()

			maxRight := tc.winW - captionRight - 6 + 1.5
			type namedRect struct {
				name string
				r    ui.Rect
			}
			var ctrls []namedRect

			splitMenuR, hasSplitMenu := tt.Find(i18n.T("gotta.menu.split_pane"))
			splitRightR, hasSplitRight := tt.Find(i18n.T("terminal.menu.split_pane_right"))
			splitDownR, hasSplitDown := tt.Find(i18n.T("terminal.menu.split_pane_down"))
			if tc.wantFold {
				if !hasSplitMenu {
					t.Fatalf("expected folded split menu button at winW=%.0f explorer=%v update=%v", tc.winW, tc.explorer, tc.updateBadge)
				}
				if hasSplitRight || hasSplitDown {
					t.Fatalf("expected split buttons folded at winW=%.0f explorer=%v update=%v", tc.winW, tc.explorer, tc.updateBadge)
				}
				ctrls = append(ctrls, namedRect{"splitMenu", splitMenuR})
			} else {
				if !hasSplitRight || !hasSplitDown {
					t.Fatalf("expected separate split buttons at winW=%.0f explorer=%v update=%v", tc.winW, tc.explorer, tc.updateBadge)
				}
				if hasSplitMenu {
					t.Fatalf("unexpected folded split menu at winW=%.0f explorer=%v update=%v", tc.winW, tc.explorer, tc.updateBadge)
				}
				ctrls = append(ctrls, namedRect{"splitRight", splitRightR}, namedRect{"splitDown", splitDownR})
			}

			insR, ok := tt.Find(i18n.T("gotta.inspector.toggle"))
			if !ok {
				t.Fatalf("inspector toggle button not found")
			}
			ctrls = append(ctrls, namedRect{"inspector", insR})

			if tc.updateBadge {
				updR, ok := tt.Find("↑ v0.2.0")
				if !ok {
					t.Fatalf("update badge not found: %v", tt.Texts())
				}
				ctrls = append(ctrls, namedRect{"updateBadge", updR})
			}

			// Every right-cluster control stays left of Windows caption controls.
			for _, c := range ctrls {
				if c.r.X+c.r.W > maxRight {
					t.Errorf("%s right edge %.2f overlaps caption boundary %.2f (rect=%+v)", c.name, c.r.X+c.r.W, maxRight, c.r)
				}
			}

			// No overlap between right-cluster siblings.
			for i := 0; i < len(ctrls); i++ {
				for j := i + 1; j < len(ctrls); j++ {
					a, b := ctrls[i].r, ctrls[j].r
					overlapX := a.X < b.X+b.W-0.5 && b.X < a.X+a.W-0.5
					overlapY := a.Y < b.Y+b.H-0.5 && b.Y < a.Y+a.H-0.5
					if overlapX && overlapY {
						t.Errorf("%s (%+v) overlaps %s (%+v)", ctrls[i].name, a, ctrls[j].name, b)
					}
				}
			}

			// + button must stay strictly left of the leftmost right-cluster control.
			addR, hasAdd := tt.Find(i18n.T("gotta.newsession.title"))
			if !hasAdd {
				t.Fatalf("new session (+) button not found")
			}
			minCtrlX := ctrls[0].r.X
			for _, c := range ctrls[1:] {
				if c.r.X < minCtrlX {
					minCtrlX = c.r.X
				}
			}
			if addR.X+addR.W > minCtrlX+0.5 {
				t.Errorf("addBtn (%+v) overlaps right cluster starting at %.2f", addR, minCtrlX)
			}

			// Verify clicking the folded split menu exposes all 4 directions.
			if tc.wantFold && tc.winW == 640 && !tc.updateBadge {
				tt.ClickAt(splitMenuR.X+splitMenuR.W/2, splitMenuR.Y+splitMenuR.H/2)
				tt.Frame()
				menu := tt.Menu()
				for _, key := range []string{
					"terminal.menu.split_pane_right",
					"terminal.menu.split_pane_down",
					"terminal.menu.split_pane_left",
					"terminal.menu.split_pane_up",
				} {
					want := i18n.T(key)
					found := false
					for _, item := range menu {
						if item == want {
							found = true
							break
						}
					}
					if !found {
						t.Errorf("folded split menu missing %q: %v", want, menu)
					}
				}
			}
		})
	}
}
