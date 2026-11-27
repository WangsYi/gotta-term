# Gotta (`gotta-term`)

[简体中文](README.md) · **English** · [Homepage](https://wangsyi.github.io/gotta-term/) · [Releases](https://github.com/WangsYi/gotta-term/releases)

A Windows terminal emulator built on [MyGo](https://github.com/egoist/mygo)'s
native UI, inspired by command-block terminals: structured blocks alongside
real ConPTY sessions, tabs and split panes, per-machine spaces, a command
palette, settings, themes, a file explorer with an integrated code editor, a
git panel, and optional [herdr](https://releases.herdr.dev) integration over
`hc`.

Gotta is early software (0.1.x) licensed under the [MIT License](LICENSE).
Windows 10/11 is the supported platform: terminals run on ConPTY using the
bundled `conpty.dll` and `OpenConsole.exe` from Windows Terminal.

> **Maintenance notice:** `gotta-term` is open-source and personally
> maintained. **Pull requests are not accepted.** See [CONTRIBUTING.md](CONTRIBUTING.md).

## Features

- **Command blocks.** Each command runs in its own block with captured
  output, exit code, bookmarking, filtering, and search. Shell integration
  scripts for PowerShell, bash, and zsh mark command boundaries using a
  per-session nonce.
- **Real terminals and TUIs.** Bare and raw sessions pass through console
  readline, alternate screen, mouse reporting, bracketed paste, and resize
  events so full-screen TUI tools and coding agents behave naturally.
- **Tabs, splits, and spaces.** Tabs hold arbitrary binary trees of panes;
  panes drag across tabs or detach into new windows. Pane controls appear as an
  unobtrusive top-center grip icon only on pane hover and expand cleanly on cue
  hover (split right/down, drag grip, menu, close) without covering TUI buttons.
- **Navigator sidebar.** Lists machines → spaces → tabs alongside running
  coding agents in compact single-line rows (agent-specific monochrome icons
  and titles tinted by live agent state), plus git views.
- **Command palette** (`Ctrl+Shift+P`) and **settings** (`Ctrl+,`), with
  built-in solid/gradient themes, Warp-compatible custom YAML themes, editable
  keybindings, UI scale controls, and configurable pane dividers.
- **File explorer** (`Alt+1`) and **code editor**: lazy tree with `.gitignore`
  matching, file-system watching, tabbed editor panes, dirty tracking, and
  local/WSL/SSHFS access.
- **Git panel** (`Alt+2`): staging, commits, branches, stashes, commit graph,
  and folder following synced with the focused pane.
- **WSL and SSH.** WSL paths keep `//wsl.localhost/<distro>` semantics; SSH
  tabs run native `ssh.exe` and share multiplexed SSH / SSHFS connections for
  the explorer, editor, and git panel.
- **herdr (`hc`, optional).** Connects to a local or remote `herdr-core` (over
  WSL or SSH) to mirror its `herdr-app` spaces, tabs, and panes bidirectionally,
  with built-in `herdr-core` management (auto discovery, system `PATH`, local
  path picker, and one-click download/update with SHA-256 verification).
- **Pasted files and images.** Clipboard files and images are materialized in
  the session's own filesystem (`%TEMP%\gotta`, WSL `/tmp`, or SSH `/tmp`) and
  pasted as shell-quoted paths.
- **Built-in auto-updater.** Checks GitHub Releases, verifies artifacts against
  `SHA256SUMS.txt`, and supports silent in-place NSIS installer upgrades (for
  both `-with-hc` and standalone editions) as well as portable `gotta.exe`
  self-replacement and restart.

## Requirements

- Windows 10/11 (`x64` or `arm64`) with ConPTY support.
- Go `1.27.3` or newer.
- Optional: a `herdr` core (`hc`) on `PATH` or under
  `%LOCALAPPDATA%\Programs\herdr-core` for `hc` machine features.

## Build and run

Clone `gotta-term` and build directly against upstream [MyGo](https://github.com/egoist/mygo):

```sh
git clone https://github.com/WangsYi/gotta-term.git
cd gotta-term

go tool mygo dev .     # hot-reload development loop
go tool mygo build .   # build app and installer into build/dev/
```

The built Windows binary lands under `build/dev/windows-amd64/gotta.exe` (as
configured in [`mygo.json`](mygo.json)).

Tests and static checks:

```sh
CGO_ENABLED=0 go test ./...
go vet ./...
go tool mygo vet .
```

To package release installers (requiring `hc.exe` and Linux `herdr-core`
tarballs or downloading them from `releases.herdr.dev`), run:

```sh
sh scripts/build-release.sh
```

This writes `build/release/gotta.exe`, the standalone NSIS installer
(`gotta-setup-<version>-amd64.exe`), the bundled core installer
(`gotta-setup-<version>-amd64-with-hc.exe`), and `SHA256SUMS.txt`.

To publish a release on GitHub via [`.github/workflows/release.yml`](.github/workflows/release.yml):
1. Update `version` in [`mygo.json`](mygo.json) (for example `0.1.6`) and push to `main` — the workflow automatically builds, creates/updates the release and bilingual Release Notes, and triggers GitHub Pages redeployment.
2. You can also tag and push (`git tag v0.1.6 && git push origin v0.1.6`), or run `workflow_dispatch` on the `Release` workflow to rebuild assets & Release Notes for the current version.

To publish the landing page under [`site/`](site/), enable **Settings → Pages → Source: GitHub Actions** so [`.github/workflows/pages.yml`](.github/workflows/pages.yml) deploys automatically (and refreshes after every `Release`).

## Configuration

User configuration is stored under `%APPDATA%\gotta`:

| File | Description |
| --- | --- |
| `settings.toml` | Application settings in TOML format (also edited by `Ctrl+,`). |
| `themes/*.yaml` | Custom themes in Warp-compatible YAML theme format. |
| `workspace.json` | Saved windows, tabs, splits, spaces, and sources. |
| `herdr-connections.json` | Saved `hc` connections. |
| `herdr-pane-names.json` | Custom names for `herdr` panes. |

Local `herdr-core` (`hc`) resolution can also be configured under `[herdr]` (or via **Settings → Features**):

```toml
[herdr]
core_mode = "auto"          # "auto" | "system" | "managed" | "custom"
core_path = ""              # local hc binary path when core_mode = "custom"
```

Pane dividers can be customized under `[appearance.panes]`:

```toml
[appearance.panes]
divider_color = "#ff8800"   # hex color; empty uses theme default
divider_width = 4           # 1–8 DIPs (default: 1)
```

Development environment variables (`GOTTA_RAW`, `GOTTA_DEBUG`, etc.) remain off
unless explicitly set. Automatic background update checks can be toggled in
Settings or via `[general] auto_check_updates` in `settings.toml` (set
`GOTTA_NO_AUTO_UPDATE=1` to disable background checks for local runs).

## Default Keys

| Shortcut | Action |
| --- | --- |
| `Ctrl+Shift+T` | New tab |
| `Ctrl+1` … `Ctrl+9` | Switch to tab 1–9 (`Ctrl+9` switches to the last tab) |
| `Ctrl+Shift+D` / `Ctrl+Shift+E` | Split right / split down |
| `Ctrl+Alt+←↑↓→` | Move pane focus |
| `Ctrl+Shift+W` | Close pane |
| `Ctrl+Shift+P` | Command palette |
| `Ctrl+,` | Settings |
| `Alt+1` / `Alt+2` | Toggle explorer / git panel |
| `Ctrl+Shift+O` | Files palette |
| `Ctrl+Shift+N` | New window |

All keybindings are customizable in Settings.

## Repository Layout

| Path | Responsibility |
| --- | --- |
| `main.go` | App entry point, window creation, startup, and session restore. |
| `internal/workspace` | Tabs, split trees, spaces, navigator, command palette, settings UI, explorer, git panel, and source syncing. |
| `internal/session` | Terminal session, ConPTY lifecycle, command blocks, prompt marks, shell integration. |
| `internal/termview` | Terminal pane view, output selection, find bar, command input editor, paste materialization. |
| `internal/pty` | ConPTY wrapper and bundled Windows Terminal binaries (`conpty.dll`, `OpenConsole.exe`). |
| `internal/hc` | Client for `herdr-core` JSON-RPC/framed protocol. |
| `internal/herdr` | Legacy `herdr` CLI bridge over SSH. |
| `internal/agentrules` | Bundled agent-detection rules and screen matcher for the navigator. |
| `internal/sshconn` | Native SSH connection pooling and channel management. |
| `internal/filetree`, `internal/editorpane`, `internal/vfs` | Explorer tree, built-in code/log editor, and Local/WSL/SSHFS abstractions. |
| `internal/gitcmd` | Local and remote SSH Git runner and parsers. |
| `internal/theme`, `internal/icons`, `internal/fonts`, `internal/i18n` | Built-in/YAML themes, SVG icon packs, bundled Hack & GottaSymbols fonts, and EN/ZH translations. |
| `internal/settings`, `internal/keymap`, `internal/history`, `internal/complete` | Settings store, keybindings, shell history, and path/command completion. |
| `internal/shell`, `internal/sshconfig` | Shell integration scripts (`pwsh.ps1`, `bash.sh`, `zsh.sh`) and `~/.ssh/config` parser. |
| `scripts/`, `build/` | Agent-rule refresh, NSIS installer hooks, and release packaging scripts. |
| `site/` | Static bilingual (ZH/EN) landing page deployed by GitHub Pages. |
| `.github/` | GitHub Actions workflows (CI, Release, Pages) and issue/PR templates. |
| [`docs/architecture.en.md`](docs/architecture.en.md) | Architecture overview (Chinese default at [`docs/architecture.md`](docs/architecture.md)). |

## Maintenance and Contributions

`gotta-term` is open-source for study, personal use, and independent forks,
but it is **personally maintained and does not accept external pull requests**.
See [`CONTRIBUTING.md`](CONTRIBUTING.md) for details.

## License

`gotta-term` is released under the [MIT License](LICENSE).

Bundled third-party components retain their respective licenses; see
[`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md) for full details:

- [MyGo](https://github.com/egoist/mygo) — MIT
- Windows Terminal ConPTY (`conpty.dll`, `OpenConsole.exe`) — MIT ([`internal/pty/conpty/LICENSE-WINDOWS-TERMINAL`](internal/pty/conpty/LICENSE-WINDOWS-TERMINAL))
- [Hack](https://github.com/source-foundry/Hack) font — MIT / Bitstream Vera ([`internal/fonts/LICENSE.md`](internal/fonts/LICENSE.md))
- Gotta Symbols (Cascadia Code subset + Nerd Fonts glyphs) — SIL OFL 1.1 / MIT ([`internal/fonts/LICENSE-SYMBOLS.md`](internal/fonts/LICENSE-SYMBOLS.md))
- [Lucide](https://lucide.dev) icons — ISC; [Simple Icons](https://simpleicons.org) — CC0 ([`internal/icons/LICENSE.md`](internal/icons/LICENSE.md))
- [Ghostty](https://github.com/ghostty-org/ghostty) (`libghostty-vt`) — MIT
- `herdr` core (`hc`, `herdr-core`) — Apache-2.0 (optional build-time bundle in `-with-hc` installers; not checked into this repository)
