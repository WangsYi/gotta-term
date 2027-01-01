//go:build scenes

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
	"gotta/internal/termview"
	"gotta/internal/updater"
	"gotta/internal/vfs"
	"gotta/internal/workspace"

	"github.com/egoist/mygo/ui"
)

// sceneInit runs the GOTTA_DEMO/GOTTA_SCENE hooks, compiled in with
// -tags scenes only: the plain build has no test scaffolding.
func sceneInit(ws *workspace.Workspace) {
	if t := ws.ActiveTab(); t != nil && t.Focused != nil {
		if pane, ok := t.Focused.Leaf.(*termview.Pane); ok {
			go runDemo(pane)
		}
	}
}

// runScenes runs the GOTTA_SCENE action list on the main thread.
func runScenes(ws *workspace.Workspace) {
	scene := strings.TrimSpace(os.Getenv("GOTTA_SCENE"))
	if scene == "" {
		return
	}
	go func() {
		d, _ := strconv.Atoi(os.Getenv("GOTTA_SCENE_DELAY"))
		if d <= 0 {
			d = 2500
		}
		time.Sleep(time.Duration(d) * time.Millisecond)
		for _, a := range strings.Split(scene, ",") {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			if strings.HasPrefix(a, "wait:") {
				if ms, err := strconv.Atoi(strings.TrimPrefix(a, "wait:")); err == nil && ms > 0 {
					time.Sleep(time.Duration(ms) * time.Millisecond)
				}
				continue
			}
			mygo.RunOnMain(func() {
				runSceneAction(ws, a)
				fmt.Printf("scene %s: %d tabs\n", a, len(ws.Tabs))
			})
			time.Sleep(300 * time.Millisecond)
		}
	}()
}

// runDemo submits GOTTA_DEMO's commands (";" separated) one by one
// once each finishes — a test hook for real-window screenshots.
func runDemo(pane *termview.Pane) {
	demo := strings.TrimSpace(os.Getenv("GOTTA_DEMO"))
	if demo == "" {
		return
	}
	var cmds []string
	for _, cmd := range strings.Split(demo, ";") {
		if cmd = strings.TrimSpace(cmd); cmd != "" {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) == 0 {
		return
	}
	i := 0
	pane.Sess.SetOnDone(func(b *session.Block) {
		if d := os.Getenv("GOTTA_DUMP"); d != "" {
			f, _ := os.OpenFile(d, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			fmt.Fprintf(f, "block %d %q exit=%d rows=%d out=%q\n", b.ID, b.Command, b.ExitCode(), b.DisplayRows(), b.Output())
			f.Close()
		}
		if i < len(cmds) {
			pane.Sess.Submit(cmds[i])
			i++
		}
	})
	go func() {
		for len(pane.Sess.CWD()) == 0 {
			time.Sleep(50 * time.Millisecond)
		}
		if pane.Sess.Bare() {
			// Bare sessions have no blocks to submit against — type
			// each command straight at the PTY.
			for _, cmd := range cmds {
				pane.Sess.SendInput([]byte(cmd + "\r"))
				time.Sleep(800 * time.Millisecond)
			}
			return
		}
		pane.Sess.Submit(cmds[0])
		i++
	}()
}

// focusedTerm is the focused terminal leaf (scenes only).
func focusedTerm(ws *workspace.Workspace) *termview.Pane {
	t := ws.ActiveTab()
	if t == nil || t.Focused == nil {
		return nil
	}
	if p, ok := t.Focused.Leaf.(*termview.Pane); ok {
		return p
	}
	return nil
}

// runSceneAction is the GOTTA_SCENE hook's action interpreter.
func runSceneAction(ws *workspace.Workspace, a string) {
	defer func() {
		fmt.Printf("  -> %d tabs\n", len(ws.Tabs))
	}()
	switch {
	case strings.HasPrefix(a, "rename:"):
		if t := ws.ActiveTab(); t != nil {
			t.Rename = strings.TrimPrefix(a, "rename:")
		}
	case strings.HasPrefix(a, "color:"):
		if t := ws.ActiveTab(); t != nil {
			t.Color = strings.TrimPrefix(a, "color:")
		}
	case a == "pin":
		ws.PinTab(ws.Active)
	case a == "reopen":
		ws.ReopenClosedSession()
	case strings.HasPrefix(a, "shell:"):
		dir := ""
		if t := ws.ActiveTab(); t != nil {
			dir = t.FocusedCWD()
		}
		if err := ws.AddTabShell(strings.TrimPrefix(a, "shell:"), dir); err != nil {
			fmt.Printf("  AddTabShell: %v\n", err)
		}
	case a == "split":
		if t := ws.ActiveTab(); t != nil {
			if err := t.Split(ws, workspace.DirH, true); err != nil {
				fmt.Printf("  Split: %v\n", err)
			}
		}
	case strings.HasPrefix(a, "splitshell:"):
		dir, sh := sceneSplitArg(strings.TrimPrefix(a, "splitshell:"))
		if err := ws.SplitShell(dir, sh); err != nil {
			fmt.Printf("  SplitShell: %v\n", err)
		}
	case strings.HasPrefix(a, "splitssh:"):
		dir, host := sceneSplitArg(strings.TrimPrefix(a, "splitssh:"))
		if err := ws.SplitSSH(dir, host); err != nil {
			fmt.Printf("  SplitSSH: %v\n", err)
		}
	case strings.HasPrefix(a, "group:"):
		// A coloured group with the active tab in it: group:<name>[:<colour>].
		// The navigator's Edge-style drawers, put on screen without a
		// person clicking one into being.
		rest := strings.TrimPrefix(a, "group:")
		name, color := rest, ""
		if i := strings.Index(rest, ":"); i >= 0 {
			name, color = rest[:i], rest[i+1:]
		}
		ws.GroupDemo(name, color)
	case strings.HasPrefix(a, "wait:"):
		// A scene-side pause: dials and shells land between actions.
		if ms, err := strconv.Atoi(strings.TrimPrefix(a, "wait:")); err == nil {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	case strings.HasPrefix(a, "ssh:"):
		ws.AddTabSSH(sshconfig.Host{Alias: strings.TrimPrefix(a, "ssh:")})
	case a == "palette":
		ws.OpenPalette()
	case strings.HasPrefix(a, "palq:"):
		ws.SetPaletteQuery(strings.TrimPrefix(a, "palq:"))
	case a == "palmode:theme":
		ws.EnterThemeMode()
	case a == "palmode:files":
		ws.EnterFilesMode()
	case a == "explorer":
		ws.ToggleExplorer()
	case a == "newsession":
		ws.OpenNewSession("", "")
	case strings.HasPrefix(a, "newsession:"):
		ws.OpenNewSession(strings.TrimPrefix(a, "newsession:"), "")
	case a == "newsession-machines-demo":
		ws.OpenQuickLaunchMachinesDemo()
	case a == "newsession-picker-demo":
		ws.OpenQuickLaunchPickerDemo()
	case a == "newsession-mkdir-demo":
		ws.OpenNewSession("ssh:dgx-head", "/home/wangs/workspace")
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ns, ok := tb.Focused.Leaf.(*workspace.NewSessionPane); ok {
				ns.OpenDirPickerForScene("/home/wangs/workspace", []string{"hg", "llm", "warp-go"}, "my-app")
			}
		}
	case a == "overview":
		ws.OpenOverviewPage()
	case a == "overview-rich":
		ws.OpenOverviewRichDemo()
	case a == "acp-demo":
		ws.OpenAgentDemo()
	case a == "question-card-demo":
		ws.OpenQuestionCardDemo()
	case a == "mem-diag-demo":
		ws.OpenMemoryDiagnostics()
	case strings.HasPrefix(a, "model-picker-roles-demo:"):
		rest := strings.TrimPrefix(a, "model-picker-roles-demo:")
		agID, role := rest, ""
		if idx := strings.IndexByte(rest, ':'); idx >= 0 {
			agID, role = rest[:idx], rest[idx+1:]
		}
		agName, proto, models := "MiniMax Code", "acp", []agentproto.ModelOption{
			{ID: "minimax/MiniMax-M4", Name: "M4"},
			{ID: "deepseek/DeepSeek-Flash-1214", Name: "DeepSeek-Flash-1214"},
			{ID: "minimax/MiniMax-M3.1-Flash", Name: "M3.1-Flash"},
			{ID: "minimax/MiniMax-M3", Name: "M3"},
			{ID: "kimi-code-plan-cn/k3", Name: "kimi-code-plan-cn/k3"},
		}
		thinkOpts := []string{"default", "low", "medium", "high", "xhigh", "max"}
		if agID == "omp" {
			agName, proto = "Oh My Pi (omp)", "rpc"
			models = []agentproto.ModelOption{
				{ID: "kimi-code-plan-cn/k3.2-flash", Name: "k3.2-flash"},
				{ID: "minimax/MiniMax-M4", Name: "M4"},
				{ID: "deepseek/deepseek-v4-flash", Name: "deepseek-v4-flash"},
				{ID: "qwen/Qwen3.7-Plus", Name: "Qwen3.7-Plus"},
			}
			thinkOpts = []string{"auto", "minimal", "low", "medium", "high", "xhigh", "max"}
		}
		ws.OpenAgentDemo()
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.AgentID = agID
				ap.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:                  agID,
					AgentName:                agName,
					Protocol:                 proto,
					TargetID:                 "local",
					Cwd:                      `E:\work\warp-go`,
					State:                    agentproto.StateIdle,
					Usage:                    agentproto.Usage{Model: models[0].ID},
					ThinkingLevel:            "high",
					AvailableThinking:        thinkOpts,
					AvailableModels:          models,
					AvailableModes: []agentproto.ModeOption{
						{ID: "default", Name: "Default"},
						{ID: "plan", Name: "Plan"},
					},
					PermissionMode: "default",
					AvailablePermissionModes: []agentproto.ModeOption{
						{ID: "default", Name: "Default"},
						{ID: "acceptEdits", Name: "Accept Edits"},
						{ID: "bypassPermissions", Name: "Bypass"},
						{ID: "auto", Name: "Auto"},
						{ID: "off", Name: "Off"},
					},
				})
				ap.OpenModelPickerForScene(role)
			}
		}
	case a == "mermaid-bubble-demo":
		ws.OpenAgentDemo()
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "claude",
					AgentName: "Claude Code",
					Protocol:  "stream-json",
					TargetID:  "local",
					Cwd:       `E:\work\warp-go`,
					SessionID: "demo-mermaid-01",
					State:     agentproto.StateIdle,
					Entries: []agentproto.Entry{
						{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: time.Now().Add(-60 * time.Second), Text: "画一下本地网关路由和协议互转的流程图，并加上用户气泡。"},
						{ID: "a-1", Kind: agentproto.EntryAssistant, Timestamp: time.Now().Add(-45 * time.Second), Text: "以下是请求路由与协议互转流程：\n\n```mermaid\nflowchart TD\n  A[Agent CLI] --> B{协议一致?}\n  B -->|是| C[直通转发 SSE]\n  B -->|否| D[协议互转]\n  D --> E[OpenAI Chat / Responses / Anthropic]\n  C --> F((上游模型))\n  E --> F\n```\n\n右上角可点击 **查看原文** 或 **复制** 源码，点击图表可放大。"},
						{ID: "u-2", Kind: agentproto.EntryUser, Timestamp: time.Now().Add(-20 * time.Second), Text: "继续补充时序图"},
						{ID: "a-2", Kind: agentproto.EntryAssistant, Timestamp: time.Now().Add(-10 * time.Second), Text: "```mermaid\nsequenceDiagram\n  participant C as Claude CLI\n  participant G as Gotta Gateway\n  participant U as DeepSeek\n  C->>G: POST /v1/messages (gt-token)\n  G->>U: POST /v1/chat/completions (sk-real)\n  U-->>G: SSE chunks\n  G-->>C: Anthropic SSE events\n```"},
					},
				})
			}
		}
	case a == "prompt-suggest-demo":
		ws.OpenAgentDemo()
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:          "claude",
					AgentName:        "Claude Code",
					Protocol:         "stream-json",
					TargetID:         "local",
					Cwd:              `E:\work\warp-go`,
					SessionID:        "demo-suggest-01",
					State:            agentproto.StateIdle,
					PromptSuggestion: "运行测试并检查 git diff",
					Entries: []agentproto.Entry{
						{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: time.Now().Add(-30 * time.Second), Text: "将新建会话改为 Orca 风格轻量浮层，并支持默认临时项目 ~/gotta-scratch。"},
						{ID: "a-1", Kind: agentproto.EntryAssistant, Timestamp: time.Now().Add(-10 * time.Second), Text: "已完成重构：\n\n- 新增居中浮层 `quicklaunch.go`，点击终端或代理直接启动，不再创建多余的“新建会话”标签页。\n- 未选择项目时默认使用 `~/gotta-scratch`（显示为 **临时**），仅在有会话时出现在侧栏。"},
					},
				})
				ap.Prompt = ""
			}
		}
	case a == "agent-waiting-demo":
		ws.OpenAgentDemo()
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:       "codex",
					AgentName:     "Codex CLI",
					Protocol:      "codex-rpc",
					TargetID:      "local",
					Cwd:           `E:\work\warp-go`,
					Title:         "Audit Agent Capabilities",
					SessionID:     "demo-waiting-01",
					State:         agentproto.StateWorking,
					Activity:      "",
					TurnStartedAt: time.Now().Add(-4 * time.Second),
					Entries: []agentproto.Entry{
						{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: time.Now().Add(-4 * time.Second), Text: "审核各个代理特性支持，并确保所有操作有即时等待提示。"},
					},
				})
				ap.Prompt = ""
			}
		}
	case a == "side-split-demo":
		ws.OpenSidePaneDemo("split")
	case a == "side-btw-demo":
		ws.OpenSidePaneDemo("btw")
	case a == "subagents-board-demo":
		ws.OpenSidePaneDemo("board")
	case a == "subagents-board-grid-demo":
		ws.OpenSidePaneDemo("board-grid")
	case a == "acp-resume":
		ws.OpenAgentDemo()
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.Prompt = "/resume"
				ap.OpenSlashCommandForScene("resume")
			}
		}
	case a == "acp-model":
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.OpenSlashCommandForScene("model")
			}
		}
	case a == "agent-lightbox":
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.OpenLightboxForScene()
			}
		}
	case strings.HasPrefix(a, "agent-prompt:"):
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.SetPromptForScene(strings.TrimPrefix(a, "agent-prompt:"))
			}
		}
	case strings.HasPrefix(a, "agent-submit:"):
		txt := strings.TrimPrefix(a, "agent-submit:")
		if tb := ws.ActiveTab(); tb != nil {
			if tb.Focused != nil {
				if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
					ap.SubmitPromptForScene(txt)
					break
				}
			}
			for _, n := range tb.Leaves() {
				if ap, ok := n.Leaf.(*workspace.AgentSessionPane); ok {
					ap.SubmitPromptForScene(txt)
					break
				}
			}
		}
	case a == "open-pi" || strings.HasPrefix(a, "open-pi:"):
		cwd := ""
		if strings.HasPrefix(a, "open-pi:") {
			cwd = strings.TrimSpace(strings.TrimPrefix(a, "open-pi:"))
		}
		if cwd == "" {
			cwd = ws.FocusedCWD()
		}
		ws.LaunchStructuredAgent(workspace.LaunchAgentRequest{
			TargetID:  "local",
			AgentID:   "pi",
			Cwd:       cwd,
			Placement: "tab",
		})
	case strings.HasPrefix(a, "open-agent:"):
		rest := strings.TrimPrefix(a, "open-agent:")
		agentID, cwd, _ := strings.Cut(rest, ":")
		agentID = strings.TrimSpace(agentID)
		cwd = strings.TrimSpace(cwd)
		if cwd == "" {
			cwd = ws.FocusedCWD()
		}
		if agentID != "" {
			ws.LaunchStructuredAgent(workspace.LaunchAgentRequest{
				TargetID:  "local",
				AgentID:   agentID,
				Cwd:       cwd,
				Placement: "tab",
			})
		}
	case a == "agent-expand-cycle":
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.ExpandWorkCycleForScene()
			}
		}
	case a == "agent-attach-demo":
		if tb := ws.ActiveTab(); tb != nil && tb.Focused != nil {
			if ap, ok := tb.Focused.Leaf.(*workspace.AgentSessionPane); ok {
				ap.OpenAttachDemoForScene()
			}
		}
	case a == "mcp-hub":
		ws.OpenMCPHubPage()
	case a == "mcp-demo":
		ws.OpenMCPDemo()
	case a == "agentshub" || a == "agents-hub":
		ws.OpenAgentsPage("")
	case a == "inspector:info":
		ws.OpenInfoDrawer()
	case a == "right-files" || a == "rightopen":
		ws.OpenFilesDrawer()
	case a == "right-git":
		ws.OpenGitDrawer()
	case a == "split-demo":
		if tb := ws.ActiveTab(); tb != nil {
			_ = tb.Split(ws, workspace.DirH, true)
		}
	case strings.HasPrefix(a, "cmd:"):
		// Type into the pane a scene just made, once its shell is up: the
		// way to put a running program — an agent, a ping — in front of the
		// camera. GOTTA_DEMO can only reach the pane the window opened with.
		if t := ws.ActiveTab(); t != nil && t.Focused != nil {
			if p, ok := t.Focused.Leaf.(*termview.Pane); ok {
				cmd := strings.TrimPrefix(a, "cmd:")
				go func() {
					for i := 0; len(p.Sess.CWD()) == 0 && i < 100; i++ {
						time.Sleep(100 * time.Millisecond)
					}
					p.Sess.Submit(cmd)
				}()
			}
		}
	case a == "outline":
		ws.OutlineOpen()
	case a == "gitpanel":
		ws.GitOpen()
	case strings.HasPrefix(a, "gittab:"):
		ws.GitOpen()
		ws.GitTab(strings.TrimPrefix(a, "gittab:"))
	case a == "xferdemo":
		ws.ExplorerXferDemo()
	case a == "xauto":
		if e := ws.Explorer(); e != nil {
			e.SetAuto(true)
			fmt.Printf("  xauto: auto=%v cwd=%q\n", true, ws.FocusedCWD())
		} else {
			fmt.Println("  xauto: no explorer")
		}
	case a == "detacheditor":
		if t := ws.ActiveTab(); t != nil && t.Focused != nil {
			if ep, ok := t.Focused.Leaf.(*editorpane.Pane); ok {
				ws.DetachEditor(ep)
			}
		}
	case a == "editdirty":
		if t := ws.ActiveTab(); t != nil && t.Focused != nil {
			if ep, ok := t.Focused.Leaf.(*editorpane.Pane); ok && ep.Active() != nil {
				ep.Active().Buf.Set("// edited in the app\n" + ep.Active().Buf.String())
			}
		}
	case strings.HasPrefix(a, "expand:"):
		if e := ws.Explorer(); e != nil {
			e.ExpandPath(strings.TrimPrefix(a, "expand:"))
		}
	case strings.HasPrefix(a, "xroot:"):
		ws.ExplorerMount(vfs.Posix, strings.TrimPrefix(a, "xroot:"), strings.TrimPrefix(a, "xroot:"))
	case strings.HasPrefix(a, "xopen:"):
		if e := ws.Explorer(); e != nil {
			_ = ws.OpenPathFS(e.Filesystem(), strings.TrimPrefix(a, "xopen:"), 0, 0)
		}
	case strings.HasPrefix(a, "openfile:") || strings.HasPrefix(a, "editor-log:"):
		raw := strings.TrimPrefix(a, "openfile:")
		if strings.HasPrefix(a, "editor-log:") {
			raw = strings.TrimPrefix(a, "editor-log:")
		}
		parts := strings.Split(raw, ":")
		line := 0
		if len(parts) > 1 && parts[0] != "" {
			if n, err := strconv.Atoi(parts[len(parts)-1]); err == nil && len(parts) > 1 {
				// keep Windows drive colon intact: only strip a
				// trailing :line when the path before it exists
				cand := strings.Join(parts[:len(parts)-1], ":")
				if _, err := os.Stat(filepath.Join(ws.FocusedCWD(), cand)); err == nil {
					line = n
					parts = parts[:len(parts)-1]
				}
			}
		}
		p := strings.Join(parts, ":")
		if !filepath.IsAbs(p) {
			p = filepath.Join(ws.FocusedCWD(), p)
		}
		_ = ws.OpenPath(p, line, 0)
	case strings.HasPrefix(a, "paldown:"):
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "paldown:")); err == nil {
			for i := 0; i < n; i++ {
				ws.PaletteDown()
			}
		}
	case strings.HasPrefix(a, "setpage:"):
		page := strings.TrimPrefix(a, "setpage:")
		if strings.EqualFold(strings.TrimSpace(page), "Keybindings") {
			page = "Keyboard shortcuts"
		}
		ws.OpenSettingsPage(page)
	case strings.HasPrefix(a, "hub-tab:"):
		idx, _ := strconv.Atoi(strings.TrimPrefix(a, "hub-tab:"))
		ws.SetMachinesHubTab(idx)
	case strings.HasPrefix(a, "hub-agent:"):
		ws.SetMachinesHubAgent(strings.TrimPrefix(a, "hub-agent:"))
	case strings.HasPrefix(a, "hub-model-popup:"):
		ws.OpenMachinesModelPopupForScene(strings.TrimPrefix(a, "hub-model-popup:"))
	case a == "hub-seed-pool":
		ws.SeedPoolDemoForScene()
	case strings.HasPrefix(a, "settings-search:"):
		if sp := ws.ActiveSettingsPane(); sp != nil {
			sp.SetQuery(strings.TrimPrefix(a, "settings-search:"))
			ws.Refresh()
			fmt.Println("  settings-search ok, query:", sp.Query())
		} else {
			fmt.Println("  settings-search: no settings pane")
		}
	case strings.HasPrefix(a, "keys-search:"):
		workspace.SetKeysQuery(strings.TrimPrefix(a, "keys-search:"))
		ws.Refresh()
	case strings.HasPrefix(a, "theme:"):
		name := strings.TrimPrefix(a, "theme:")
		settings.Current().Set(func(v *settings.Values) { v.Theme = name })
	case a == "agent-dialog":
		ws.OpenAgentLaunchDialog()
	case a == "agui-demo":
		ws.OpenAGUIDemo()
	case a == "codex-features-demo":
		ws.OpenCodexFeaturesDemo()
	case a == "projects-active-only":
		ws.ToggleProjectsActiveOnlyForScene(true)
	case a == "projects-active-demo":
		ws.OpenCodexFeaturesDemo()
		ws.MarkActiveAgentWorkingForScene()
	case a == "about-update-beta-demo":
		updater.Default().SetSnapshotForScene(updater.Snapshot{
			Status:         updater.StatusAvailable,
			CurrentVersion: "0.2.0-beta.1",
			Channel:        updater.ChannelBeta,
			Mode:           updater.ModeInstallerStandalone,
			Release: &updater.Release{
				Tag:        "v0.2.0-beta.2",
				Version:    "0.2.0-beta.2",
				Prerelease: true,
				HTMLURL:    "https://github.com/WangsYi/gotta-term/releases/tag/v0.2.0-beta.2",
				Notes:      "### Beta Preview\n- Switch Stable / Beta channels right inside Settings → About\n- Inline check, release notes, Download & Restart flow\n- Resumable Range downloads with mandatory SHA-256 verification\n- ETag caching, Atom fallback & optional HTTPS mirror",
				Asset:      updater.Asset{Name: "gotta-setup-0.2.0-beta.2-amd64.exe", Size: 11800000},
			},
		})
		ws.OpenSettingsPage("About")
	case a == "update-beta-demo":
		updater.Default().SetSnapshotForScene(updater.Snapshot{
			Status:         updater.StatusAvailable,
			CurrentVersion: "0.2.0-beta.1",
			Channel:        updater.ChannelBeta,
			Mode:           updater.ModeInstallerStandalone,
			Release: &updater.Release{
				Tag:        "v0.2.0-beta.2",
				Version:    "0.2.0-beta.2",
				Prerelease: true,
				HTMLURL:    "https://github.com/WangsYi/gotta-term/releases/tag/v0.2.0-beta.2",
				Notes:      "### Beta Preview\n- Added Beta / Stable update channel switcher\n- Resumable Range downloads with SHA-256 verification\n- ETag caching, Atom fallback & optional HTTPS mirror\n- Two-stage Download then Restart & Update flow",
				Asset:      updater.Asset{Name: "gotta-setup-0.2.0-beta.2-amd64.exe", Size: 11800000},
			},
		})
		ws.OpenUpdateDialog()
	case a == "update-ready-demo":
		updater.Default().SetSnapshotForScene(updater.Snapshot{
			Status:         updater.StatusReady,
			CurrentVersion: "0.2.0-beta.1",
			Channel:        updater.ChannelBeta,
			Mode:           updater.ModeInstallerStandalone,
			StagedPath:     "cached.exe",
			Release: &updater.Release{
				Tag:        "v0.2.0-beta.2",
				Version:    "0.2.0-beta.2",
				Prerelease: true,
				HTMLURL:    "https://github.com/WangsYi/gotta-term/releases/tag/v0.2.0-beta.2",
				Asset:      updater.Asset{Name: "gotta-setup-0.2.0-beta.2-amd64.exe", Size: 11800000},
			},
		})
		ws.OpenUpdateDialog()
	case a == "agents-page":
		ws.OpenAgentsPage("")
	case a == "daemon-pane":
		ws.SpawnDaemonTab("local", "tests", "", "", nil)
	case strings.HasPrefix(a, "setlabel:"):
		ws.SetFocusedPaneLabel(strings.TrimPrefix(a, "setlabel:"))
	case a == "skill-settings":
		ws.OpenSettingsPage("Features")
	case a == "confirm-tab":
		settings.Current().Set(func(v *settings.Values) { v.ConfirmCloseSession = true })
		if t := ws.ActiveTab(); t != nil && t.Focused != nil && t.Focused.Leaf != nil {
			if p, ok := t.Focused.Leaf.(*termview.Pane); ok {
				go func() {
					for len(p.Sess.CWD()) == 0 {
						time.Sleep(100 * time.Millisecond)
					}
					p.Sess.Submit("ping 127.0.0.1 -t")
					time.Sleep(1500 * time.Millisecond)
					mygo.RunOnMain(func() { ws.RequestCloseTab(ws.Active) })
				}()
			}
		}
	case strings.HasPrefix(a, "sel:"):
		if p := focusedTerm(ws); p != nil {
			i, _ := strconv.Atoi(strings.TrimPrefix(a, "sel:"))
			p.ClickBlock(i, 0)
			fmt.Println("  sel blocks:", len(p.Sess.Blocks()), "count:", p.SelCount())
		} else {
			fmt.Println("  sel: no term pane")
		}
	case strings.HasPrefix(a, "seladd:"):
		if p := focusedTerm(ws); p != nil {
			i, _ := strconv.Atoi(strings.TrimPrefix(a, "seladd:"))
			p.ClickBlock(i, ui.Ctrl)
		}
	case strings.HasPrefix(a, "mark:"):
		if p := focusedTerm(ws); p != nil {
			i, _ := strconv.Atoi(strings.TrimPrefix(a, "mark:"))
			p.BookmarkIdx(i)
		}
	case strings.HasPrefix(a, "filter:"):
		if p := focusedTerm(ws); p != nil {
			parts := strings.SplitN(strings.TrimPrefix(a, "filter:"), ":", 2)
			i, _ := strconv.Atoi(parts[0])
			q := ""
			if len(parts) > 1 {
				q = parts[1]
			}
			p.SetFilterQ(i, q)
			f := p.FilterFor(p.Sess.Blocks()[i])
			fmt.Println("  filter set:", f != nil, f.Query, f.Active)
		}
	case strings.HasPrefix(a, "findbar:"):
		if p := focusedTerm(ws); p != nil {
			p.OpenFindQ(strings.TrimPrefix(a, "findbar:"))
		}
	case strings.HasPrefix(a, "scrolly:"):
		if p := focusedTerm(ws); p != nil {
			f, _ := strconv.ParseFloat(strings.TrimPrefix(a, "scrolly:"), 32)
			p.ScrollY(float32(f))
		}
	case a == "pasting":
		if p := focusedTerm(ws); p != nil {
			p.SetPastePreview("pasted.png", 1480*1024, "/tmp", false)
		}
	case a == "pasting:dup":
		if p := focusedTerm(ws); p != nil {
			p.SetPastePreview("pasted.png", 1480*1024, "/tmp", true)
		}
	case a == "sessclose":
		if p := focusedTerm(ws); p != nil {
			p.Sess.Close()
		}
	case a == "exit":
		if p := focusedTerm(ws); p != nil {
			p.Sess.Submit("exit")
		}
	case a == "daemon-upgrade-badge-demo":
		ws.DaemonUpgradeBadgeDemo("dgx-head")
	case a == "perf-demo":
		ws.PerfDemo()
	case a == "editor-lsp-demo":
		if err := ws.OpenEditorLSPDemo(); err != nil {
			fmt.Printf("  editor-lsp-demo: %v\n", err)
		}
	case a == "project-explorer-demo":
		demoDir := prepareProjectExplorerDemoDir()
		ws.OpenProjectExplorerDemo(demoDir, "OrderService")
	case a == "split-agents-demo":
		tb := ws.ActiveTab()
		if tb != nil {
			a1 := workspace.NewAgentSessionPane(ws, agentproto.NewDemoSession(agentproto.Snapshot{
				AgentID:   "codex",
				AgentName: "Codex CLI",
				Title:     "Refactor split tree",
				Protocol:  "app-server",
				TargetID:  "local",
				Cwd:       `e:\work\warp-go`,
				State:     agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "Split Codex and Pi side by side"},
					{ID: "a1", Kind: agentproto.EntryAssistant, Text: "Ready. You can drag either tab to combine or pull up to the tab bar to separate."},
				},
			}), workspace.LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: `e:\work\warp-go`})
			a2 := workspace.NewAgentSessionPane(ws, agentproto.NewDemoSession(agentproto.Snapshot{
				AgentID:   "pi",
				AgentName: "Pi",
				Title:     "Verify drag zones",
				Protocol:  "rpc",
				TargetID:  "local",
				Cwd:       `e:\work\warp-go`,
				State:     agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u2", Kind: agentproto.EntryUser, Text: "Check split picker and pull-tab"},
					{ID: "a2", Kind: agentproto.EntryAssistant, Text: "All drop zones and separate-to-tab actions are mounted cleanly."},
				},
			}), workspace.LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `e:\work\warp-go`})
			n1 := &workspace.PaneNode{Leaf: a1, TargetID: "local"}
			n2 := &workspace.PaneNode{Leaf: a2, TargetID: "local"}
			tb.Root = &workspace.PaneNode{Dir: workspace.DirH, Percent: 50, Ch: [2]*workspace.PaneNode{n1, n2}}
			tb.Focused = n2
		}
	case a == "timeline-rail-demo":
		tb := ws.ActiveTab()
		if tb != nil {
			base := time.Date(2026, 12, 27, 19, 4, 0, 0, time.Local)
			prompts := []struct {
				min int
				txt string
			}{
				{0, "你又卡了几个小时了"},
				{2, "能直接一键安装配置对应lsp么"},
				{5, "是"},
				{67, "发"},
				{126, "远程时点击文件链接报错"},
				{139, "我们测试下遥控器的语音，看看为什么识别慢"},
				{165, "发"},
				{201, "支持lsp后应该有完善的代码查看功能"},
				{260, "暂时禁用lsp相关的代码吧"},
				{275, "左侧session名和tab标题不一致"},
				{290, "远端重启daemon时会话重连修复"},
				{310, "markdown预览右上角切图标"},
				{320, "本地文件链接点击直接打开"},
				{332, "支持csv预览及表格式编辑"},
				{345, "大文件流式加载秒开"},
				{360, "新建分屏时提示新建的类型"},
				{375, "自由拖动agent tab组合分屏"},
				{385, "支持类似这种的时间线"},
			}
			var ents []agentproto.Entry
			for i, pr := range prompts {
				ts := base.Add(time.Duration(pr.min) * time.Minute)
				ents = append(ents,
					agentproto.Entry{ID: fmt.Sprintf("u-%d", i+1), Kind: agentproto.EntryUser, Timestamp: ts, Text: pr.txt},
					agentproto.Entry{ID: fmt.Sprintf("a-%d", i+1), Kind: agentproto.EntryAssistant, Timestamp: ts.Add(20 * time.Second), Text: "已完成对应修改并通过测试验证。"},
				)
			}
			ap := workspace.NewAgentSessionPane(ws, agentproto.NewDemoSession(agentproto.Snapshot{
				AgentID:   "codex",
				AgentName: "Codex CLI",
				Title:     "Adding LSP support and remote fixes",
				Protocol:  "app-server",
				TargetID:  "local",
				Cwd:       `e:\work\warp-go`,
				State:     agentproto.StateIdle,
				Entries:   ents,
			}), workspace.LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: `e:\work\warp-go`})
			ap.PinTimelineRailPreview(0)
			tb.Root = &workspace.PaneNode{Leaf: ap, TargetID: "local"}
			tb.Focused = tb.Root
		}
	case a == "html-preview-demo":
		dir := filepath.Join(os.TempDir(), "gotta-html-demo")
		_ = os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, "dashboard.html")
		html := `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<style>
  body { margin: 0; font-family: system-ui, sans-serif; background: #12100e; color: #f5f2eb; padding: 36px; }
  .card { background: #1d1916; border: 1px solid #322d29; border-radius: 12px; padding: 24px; max-width: 680px; }
  h1 { margin: 0 0 8px; font-size: 22px; color: #e8b84b; }
  p { margin: 0; color: #b8b0a4; line-height: 1.6; }
  .badge { display: inline-block; margin-top: 14px; padding: 4px 10px; border-radius: 999px; background: rgba(232,184,75,0.16); color: #e8b84b; font-size: 12px; }
</style>
</head>
<body>
  <div class="card">
    <h1>Gotta 内置 HTML 实时预览</h1>
    <p>打开 .html / .htm / .xhtml 自动进入内置预览；点击右上角代码图标可切回源码编辑，点击外链图标可用默认浏览器打开或下载远程文件。</p>
    <span class="badge">Live WebView2 Preview</span>
  </div>
</body>
</html>`
		_ = os.WriteFile(p, []byte(html), 0o644)
		_ = ws.OpenPathPreviewFS(vfs.Local, p)
	case a == "agent-sleep-demo":
		tb := ws.ActiveTab()
		if tb != nil {
			ap := workspace.NewAgentSessionPane(ws, agentproto.NewDemoSession(agentproto.Snapshot{
				AgentID:   "opencode",
				AgentName: "OpenCode",
				Title:     "Memory audit",
				Protocol:  "acp",
				TargetID:  "local",
				Cwd:       `e:\work\warp-go`,
				SessionID: "oc-demo-1",
				State:     agentproto.StateIdle,
				Usage:     agentproto.Usage{Model: "claude-sonnet-4"},
				Entries: []agentproto.Entry{
					{ID: "u-1", Kind: agentproto.EntryUser, Text: "为什么内存占用这么高"},
					{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "已释放后台 OpenCode 进程并保留完整对话记录。下次发消息或点击底部「休眠中」即可自动恢复。"},
				},
			}), workspace.LaunchAgentRequest{TargetID: "local", AgentID: "opencode", Cwd: `e:\work\warp-go`})
			tb.Root = &workspace.PaneNode{Leaf: ap, TargetID: "local"}
			tb.Focused = tb.Root
			ws.SleepAgentSession(ap)
		}
	case strings.HasPrefix(a, "set:"):
		kv := strings.TrimPrefix(a, "set:")
		if k, v, ok := strings.Cut(kv, "="); ok {
			settings.Current().Set(func(vv *settings.Values) { applySceneKV(vv, k, v) })
		}
	default:
		ws.Run(a)
	}
}

// applySceneKV is the scene hook's settings writer ("set:font_size=…").
func applySceneKV(v *settings.Values, k, val string) {
	switch k {
	case "font_size":
		if f, err := strconv.ParseFloat(val, 32); err == nil {
			v.FontSize = float32(f)
		}
	case "ui_font":
		v.UIFontName = val
	case "chat_width":
		v.ChatWidth = val
	case "chat_font_size":
		if f, err := strconv.ParseFloat(val, 32); err == nil {
			v.ChatFontSize = float32(f)
		}
	case "editor_font":
		v.EditorFontName = val
	case "editor_font_size":
		if f, err := strconv.ParseFloat(val, 32); err == nil {
			v.EditorFontSize = float32(f)
		}
	case "ui_zoom":
		if f, err := strconv.ParseFloat(val, 32); err == nil {
			v.UIZoom = float32(f)
		}
	case "ui_text_scale":
		if f, err := strconv.ParseFloat(val, 32); err == nil {
			v.UITextScale = float32(f)
		}
	case "theme":
		v.Theme = val
	case "font":
		v.FontName = val
	case "language":
		v.Language = val
	}
}

func sceneSplitArg(rest string) (int, string) {
	switch {
	case strings.HasPrefix(rest, "v:"):
		return workspace.DirV, strings.TrimPrefix(rest, "v:")
	case strings.HasPrefix(rest, "down:"):
		return workspace.DirV, strings.TrimPrefix(rest, "down:")
	case strings.HasPrefix(rest, "h:"):
		return workspace.DirH, strings.TrimPrefix(rest, "h:")
	case strings.HasPrefix(rest, "right:"):
		return workspace.DirH, strings.TrimPrefix(rest, "right:")
	}
	return workspace.DirH, rest
}

// prepareProjectExplorerDemoDir builds a deterministic temporary C# .sln +
// .csproj solution for the `project-explorer-demo` scene hook.
func prepareProjectExplorerDemoDir() string {
	dir := filepath.Join(os.TempDir(), "gotta-proj-explorer-demo")
	apiDir := filepath.Join(dir, "src", "Contoso.Api")
	testDir := filepath.Join(dir, "tests", "Contoso.Tests")
	_ = os.MkdirAll(apiDir, 0o755)
	_ = os.MkdirAll(testDir, 0o755)

	sln := "Microsoft Visual Studio Solution File, Format Version 12.00\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Contoso.Api", "src\Contoso.Api\Contoso.Api.csproj", "{11111111-1111-1111-1111-111111111111}"` + "\r\nEndProject\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Contoso.Tests", "tests\Contoso.Tests\Contoso.Tests.csproj", "{22222222-2222-2222-2222-222222222222}"` + "\r\nEndProject\r\n"
	apiCSProj := `<Project Sdk="Microsoft.NET.Sdk.Web">
  <PropertyGroup>
    <TargetFramework>net8.0</TargetFramework>
    <OutputType>Exe</OutputType>
  </PropertyGroup>
</Project>
`
	testCSProj := `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net8.0</TargetFramework>
    <IsPackable>false</IsPackable>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="xunit" Version="2.9.0" />
    <ProjectReference Include="..\..\src\Contoso.Api\Contoso.Api.csproj" />
  </ItemGroup>
</Project>
`
	programCS := `using System;

namespace Contoso.Api;

public sealed class OrderService
{
    public string ProcessOrder(string id, decimal total)
    {
        return $"Order {id}: {total:C}";
    }
}
`
	testsCS := `using Xunit;
using Contoso.Api;

namespace Contoso.Tests;

public class OrderTests
{
    [Fact]
    public void ProcessOrder_FormatsSummary()
    {
        var svc = new OrderService();
        Assert.Contains("ORD-1", svc.ProcessOrder("ORD-1", 42.50m));
    }
}
`
	_ = os.WriteFile(filepath.Join(dir, "Contoso.sln"), []byte(sln), 0o644)
	_ = os.WriteFile(filepath.Join(apiDir, "Contoso.Api.csproj"), []byte(apiCSProj), 0o644)
	_ = os.WriteFile(filepath.Join(testDir, "Contoso.Tests.csproj"), []byte(testCSProj), 0o644)
	_ = os.WriteFile(filepath.Join(apiDir, "Program.cs"), []byte(programCS), 0o644)
	_ = os.WriteFile(filepath.Join(testDir, "OrderTests.cs"), []byte(testsCS), 0o644)
	return dir
}
