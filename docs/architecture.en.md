# Architecture

[简体中文](architecture.md) · **English**

Gotta (`gotta-term`) is a MyGo app: `main.go` builds a window,
`internal/workspace` draws it, and everything below that is plain Go.

## The model

```
window → spaces → tabs → panes
```

- **Space** — a place to work on one machine. A space's key is
  `<machine>/<space id>`; this machine's machine part is empty (`/main`).
- **Tab** — one piece of work inside a space. It holds a tree of panes: leaves
  are shells, editor panes, SSH sessions or streams of a machine's terminal.
- **Pane** — a leaf of a tab's tree. Splits are rows and columns with weights.

Two kinds of spaces, with different tabs:

- **Ordinary spaces** — this machine, a WSL distro or an SSH host. Every
  machine has an implicit default space (`main`); the user can add more. Tabs
  are ordinary shells, WSL sessions or ssh processes.
- **herdr spaces** — one herdr machine's own work areas, read from its core's
  `herdr-app` document. Their tabs stream that machine's terminals; the
  document, not this window, says what a space holds.

## Sources

A pane that streams another machine's terminal remembers a `Source`. The
`localSource` covers shells of this window; a `herdrSource` wraps one herdr core
(`internal/hc`) and answers the `Source` interface: groups (spaces), entries
(tabs), open (a `PaneSpec`), status, and document writes.

herdr's document is the truth about its spaces, so this window writes to it
too: adding a tab, closing one, moving a pane between spaces, renaming or
closing a space. Writes are serialized (`wmu`) and carry the document version
they read (`lver`), so two writers cannot silently overwrite each other. A
terminal address in a document reached through the local core is spelled
`machine/term` here and bare `term` there; the layout is qualified on read and
localized on write.

## Sessions and panes

- `internal/session` owns a ConPTY and the block model. Shell integration
  scripts mark command boundaries; a per-session nonce tells our markers from
  what the user typed. `session.NewBare` drives the console's own readline, so
  interactive programs behave; `session.NewRaw` runs a program (`ssh`, `hc attach`)
  as the session itself.
- `internal/termview` draws a session: blocks, the input editor, the menus and
  the pane chrome. The input cursor is homed to the editor's logical line
  before submit or render.
- `internal/pty` wraps ConPTY and bundles Windows Terminal's `conpty.dll` and
  `OpenConsole.exe`.

## Threading

Panes, sessions, tabs, spaces and the tree are mutated on the UI thread only.
Background work (dials, refreshes, file-system watchers, document writes) sends
results back through buffered channels drained at the top of `View`, or through
`Workspace.post`. `Invalidate` is the only call a worker makes directly; never
read an editor's state off the UI thread (`Buffer.String()` is the safe
snapshot).

## Filesystems and git

`internal/vfs` has three implementations behind one interface: `Local`,
`Posix` (WSL through `//wsl.localhost/<distro>`; the double slash must survive
path cleaning) and `SSHFS` (shared SSH / batch channel operations, always off
the UI thread). The explorer and editor use them; remote trees skip file
watching and mtime polling.

`internal/gitcmd` runs git either as a local process or over an ssh channel,
and recognizes git's own messages so a folder that is not a repository reads as
a friendly state instead of a raw `exit status 128`.

## Persistence

`workspace.json` in the config directory keeps windows, tabs, pane trees,
spaces and the sources their panes stream from. Restore dials the sources first
and holds their tabs until the machines answer; a herdr machine's spaces come
from its document when the connection is up.

`settings.toml` is the settings store (TOML configuration layout); custom themes
are YAML files under `themes/`.

## Where things live

| Package | Responsibility |
| --- | --- |
| `internal/workspace` | The window: tabs, splits, spaces, navigator, palette, settings page, explorer, git panel, drag and drop, restore. |
| `internal/session` | PTY session, blocks, prompt marks, shell integration. |
| `internal/termview` | Terminal pane rendering and input. |
| `internal/pty` | ConPTY wrapper and bundled console binaries. |
| `internal/hc` | `herdr` core client: connection, terminals, documents, events. |
| `internal/herdr` | Older `herdr` CLI bridge (control/observe streams over ssh). |
| `internal/agentrules` | Bundled agent-detection rules and screen matcher for the navigator. |
| `internal/sshconn` | Native SSH connection pooling and multiplexed channel handling. |
| `internal/filetree` | Lazy file tree with `.gitignore` matching and a watch. |
| `internal/editorpane` | Code editor pane and the paged log viewer. |
| `internal/vfs` | Local, WSL and SSHFS filesystems. |
| `internal/gitcmd` | Git client over a local process or ssh. |
| `internal/theme` | Built-in themes, custom YAML themes, derived UI colors. |
| `internal/icons` | Swappable icon packs (Lucide + Simple Icons + custom agent SVGs). |
| `internal/fonts` | Bundled Hack and GottaSymbols fonts. |
| `internal/i18n` | Translations (English and Chinese). |
| `internal/settings` | Typed settings store and its file watcher. |
| `internal/keymap` | Keybinding table and user overrides. |
| `internal/history`, `internal/complete` | Shell history and path/command completion. |
| `internal/shell`, `internal/sshconfig` | Shell integration scripts and `~/.ssh/config`. |
