# Architecture

[简体中文](architecture.md) · **English**

Gotta (`gotta-term`) is a MyGo app: `main.go` builds a window (or dispatches `--daemon` / programmatic CLI subcommands), `internal/workspace` draws the UI, and everything below that is plain Go.

## The model

```
daemon (local or SSH) → sessions → tabs → panes (labeled)
```

- **Space** — a Workspace-First group (`local/main` or user-created groups). Tabs hold a binary split tree of leaves: shells, daemon-backed persistent streams, editor panes, or SSH sessions.
- **Pane** — a leaf of a tab's tree. Splits are rows and columns with weights. Pasting a file or image stages it to `%TEMP%`, WSL `/tmp`, or SSH `/tmp` over SSHFS.
- **Persistent Daemon (`internal/daemon`)** — a Rex-style background server (`gotta --daemon` locally, or `gotta-daemon` over SSH) that owns PTY processes, 256 KiB ANSI replay ringbuffers, ANSI-stripped scrollback buffers (`ScreenBuffer`), OSC 7501/7577 states, and Rex-style labels (`--label`). Closing the Gotta window closes only `AttachStream` sockets and leaves running shells and coding agents alive in the background.

## Agent Control Plane & Protocols

- **Programmatic CLI (`internal/cli` + `cmd/gotta-cli`)** — provides `status`, `ls`, `new`, `run`, `split`, `capture`, `wait`, `send`, `send-key`, `inspect`, `rename`, `kill`/`close`, `resume`, `agent`, `skill`, and `server` (`--json`, `-S <host>`). Splitting from inside a pane injects `ui.action` events so an attached Gotta window opens the split live.
- **Environment coordinates** — every daemon-spawned PTY receives `GOTTA_PANE`, `GOTTA_SESSION`, `GOTTA_SERVER`, `GOTTA_HOST`, `GOTTA_PANE_LABEL`, and `OSC7577_TOKEN`.
- **OSC 7501 (Program Status Protocol)** — coding agents report live `idle / working / done / blocked / error` state; `internal/agentrules` provides screen-pattern fallback for agents that do not emit OSC 7501.
- **OSC 7577 (Program Resume Protocol)** — programs sign restart commands (`argv` + `cwd`) with `SHA-256(body + ":" + OSC7577_TOKEN)` MACs; verified specs persist to `resume.json` (never storing the secret token) and can be restored manually or via `DaemonAutoResume`.
- **CLI Agent Launcher & Skill Setup (`internal/agentcli`)** — catalogs and detects local coding-agent CLIs (`claude`, `codex`, `gemini`, `opencode`, `pi`, `aider`) and writes Gotta's `SKILL.md` into agent skill directories via `gotta skill setup`.

## Remote SSH Daemon & Multiplexing

- **`internal/sshconn`** maintains one pooled, multiplexed `golang.org/x/crypto/ssh` connection per target (`shell` PTYs, SFTP, exec channels, and `DialTCP` `direct-tcpip` tunnels).
- **`internal/daemon/remote.go`** probes `uname` and `gotta-daemon --version` over `sshconn`, uploads and starts a matching static pure-Go `cmd/gotta-daemon` binary (`linux/amd64` or `linux/arm64`) when needed, and tunnels RPC, event streams, and `AttachStream`s over `DialTCP`.

## Sessions and panes

- `internal/session` owns local/stream ConPTY sessions, bare interactive shells (`session.NewBare`), raw/stream sessions (`session.NewRaw`, `session.NewStream`), OSC 7/133/7501 parsing, and block models.
- `internal/termview` renders a session: terminal grid, blocks, input editor, menus, and pane chrome.
- `internal/pty` wraps Windows ConPTY (bundling `conpty.dll` + `OpenConsole.exe`) and Linux/macOS PTYs so `internal/daemon` compiles across all targets with `CGO_ENABLED=0`.

## Threading

Panes, sessions, tabs, spaces, and daemon UI snapshots are mutated on the UI thread only. Background work (daemon RPC/event loops, SSH dials, agent detection, file watchers) delivers results via buffered channels drained at the top of `View`, or through `Workspace.post`. `Invalidate` is the only call a worker makes directly; never read an editor's state off the UI thread (`Buffer.String()` is the safe snapshot).

## Filesystems and git

`internal/vfs` provides `Local`, `Posix` (WSL via `//wsl.localhost/<distro>`), and `SSHFS` (shared SSH / SFTP channels off the UI thread). `internal/gitcmd` runs git locally, inside WSL, or over SSH.

## Persistence

- `workspace.json` keeps windows, tabs, pane trees, spaces, and optional `DaemonHost` / `DaemonPaneID` / `DaemonLabel` bindings so relaunching Gotta reattaches live daemon panes.
- `settings.toml` is the TOML settings store (including `[daemon]` and `[agent]` settings); custom themes are YAML files under `themes/`.
- `daemon.json` and `resume.json` live in the daemon state directory (`%LOCALAPPDATA%\gotta\daemon` on Windows, `~/.local/state/gotta/daemon` on Linux/macOS, overridable with `GOTTA_DAEMON_STATE`).

## Where things live

| Package | Responsibility |
| --- | --- |
| `internal/workspace` | Window, tabs, splits, spaces, navigator, daemon/background strips, agent launcher & skill UX, palette, settings, explorer, git panel, restore. |
| `internal/daemon` | Persistent session/pane/PTY server, 256 KiB ringbuffer, `ScreenBuffer`, OSC 7501/7577 verification, RPC/event/binary attach server & SSH tunnel client. |
| `internal/cli` | Rex-style programmatic CLI (`run`, `split`, `wait`, `capture`, `send`, `send-key`, `inspect`, `rename`, `kill`, `resume`, `agent`, `skill`, `server`). |
| `cmd/gotta-daemon` | Standalone pure-Go daemon binary for remote SSH Linux/macOS hosts and local background execution. |
| `cmd/gotta-cli` | Console-subsystem CLI binary for scripting and coding-agent tool calls. |
| `internal/agentcli` | External CLI agent catalog, binary detection, launch command builder, and `SKILL.md` setup (`claude`, `codex`, `gemini`, `opencode`, `pi`). |
| `internal/agentrules` | Bundled agent-detection rules and screen matcher for the navigator. |
| `internal/session` | PTY session, bare/stream sessions, OSC 7501 status, prompt marks, shell integration. |
| `internal/termview` | Terminal pane rendering and input. |
| `internal/pty` | Cross-platform PTY (`ConPTY` on Windows, `/dev/ptmx` on Unix). |
| `internal/sshconn` | Pooled multiplexed SSH transport (`shell`, SFTP, `Exec`, `DialTCP`). |
| `internal/filetree`, `internal/editorpane` | Lazy file tree, code editor pane, and paged log viewer. |
| `internal/vfs`, `internal/gitcmd` | Local/WSL/SSHFS filesystems and git client. |
| `internal/theme`, `internal/icons`, `internal/fonts`, `internal/i18n`, `internal/settings`, `internal/keymap`, `internal/shell`, `internal/sshconfig` | Themes, icons, fonts, translations, settings, keybindings, shell integration, and SSH config parser. |
