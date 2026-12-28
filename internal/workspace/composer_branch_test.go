package workspace

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/gitcmd"
)

func TestComposerModelPillNeverShowsSessionTitle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	cases := []struct {
		name string
		snap agentproto.Snapshot
		want string
	}{
		{
			name: "active model shown",
			snap: agentproto.Snapshot{
				AgentID:   "minimax",
				AgentName: "MiniMax Code",
				Title:     "Fix login redirect bug",
				State:     agentproto.StateIdle,
				Usage:     agentproto.Usage{Model: "litellm/glm-5.3-flash"},
			},
			want: "glm-5.3-flash",
		},
		{
			name: "falls back to first available model before session title",
			snap: agentproto.Snapshot{
				AgentID:   "minimax",
				AgentName: "MiniMax Code",
				Title:     "Fix login redirect bug",
				State:     agentproto.StateIdle,
				AvailableModels: []agentproto.ModelOption{
					{ID: "minimax/MiniMax-M3", Name: "MiniMax-M3"},
				},
			},
			want: "MiniMax-M3",
		},
		{
			name: "falls back to agent display name, never session title",
			snap: agentproto.Snapshot{
				AgentID:   "minimax",
				AgentName: "MiniMax Code",
				Title:     "Fix login redirect bug",
				State:     agentproto.StateIdle,
			},
			want: "MiniMax Code",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := agentproto.NewDemoSession(tc.snap)
			ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
				AgentID:  "minimax",
				TargetID: "local",
				Cwd:      t.TempDir(),
			})
			tt := ui.NewTester(func(c *ui.Context) {
				ap.renderComposer(c, c.Theme(), tc.snap, c.Theme().Accent)
			}, 960, 240)
			tt.Frame()
			tt.Frame()

			texts := strings.Join(tt.Texts(), " | ")
			if !strings.Contains(texts, tc.want) {
				t.Fatalf("composer missing expected model label %q: %s", tc.want, texts)
			}
			if strings.Contains(texts, "Fix login redirect bug") {
				t.Fatalf("composer erroneously showed session title instead of model name: %s", texts)
			}
		})
	}
}

func TestAgentStatusStripShowsCurrentGitBranch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	repoDir := t.TempDir()
	w.gitClientFor = func(tg *gitTarget) *gitcmd.Client {
		return gitcmd.New(tg.dir, "", false, func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
			if len(args) >= 2 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
				return []byte("feat/status-branch\n"), nil
			}
			return nil, nil
		})
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "minimax",
		AgentName: "MiniMax Code",
		TargetID:  "local",
		Cwd:       repoDir,
		Title:     "Implement branch badge",
		State:     agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		AgentID:  "minimax",
		TargetID: "local",
		Cwd:      repoDir,
	})
	w.Tabs = nil
	w.Active = -1
	w.pushTabIn(ap, "MiniMax Code", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 720)
	waitFor(t, tt, func() bool {
		for _, txt := range tt.Texts() {
			if txt == "feat/status-branch" {
				return true
			}
		}
		return false
	}, "git branch rendered in agent status strip")

	if err := tt.Click("feat/status-branch"); err != nil {
		t.Fatalf("click branch pill: %v", err)
	}
	tt.Frame()
	if !w.rightOpen || w.rightPage != rightGit {
		t.Fatalf("clicking branch pill did not open Git inspector: rightOpen=%v rightPage=%d", w.rightOpen, w.rightPage)
	}
}
