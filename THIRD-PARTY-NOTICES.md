Third-Party Notices
===================

`gotta-term` (Gotta) bundles or depends upon the following third-party software,
fonts, icons, and data, each of which retains its own license and copyright
notices.

--------------------------------------------------------------------------------
1. MyGo (`github.com/egoist/mygo`) — MIT License
--------------------------------------------------------------------------------
Used as the native UI framework, terminal view plugin, and build tool.
`internal/pty/pty*.go` also adapts PTY helpers originally authored in MyGo's
internal PTY package under the MIT License.

--------------------------------------------------------------------------------
2. Windows Terminal ConPTY (`conpty.dll`, `OpenConsole.exe`) — MIT License
--------------------------------------------------------------------------------
Bundled in `internal/pty/conpty/{x64,arm64}/` and embedded into Windows builds.
Copyright (c) Microsoft Corporation. All rights reserved.
See `internal/pty/conpty/LICENSE-WINDOWS-TERMINAL`.

--------------------------------------------------------------------------------
3. Ghostty (`libghostty-vt`) — MIT License
--------------------------------------------------------------------------------
Terminal emulation used via MyGo's terminal plugin.

--------------------------------------------------------------------------------
4. Inter Typeface (`internal/fonts/Inter-*.ttf`) — SIL OFL 1.1
--------------------------------------------------------------------------------
Copyright (c) 2016 The Inter Project Authors (SIL Open Font License 1.1).
See `internal/fonts/LICENSE-INTER.md` for the full license text.

--------------------------------------------------------------------------------
5. Hack Typeface (`internal/fonts/Hack-*.ttf`) — MIT + Bitstream Vera License
--------------------------------------------------------------------------------
Copyright (c) 2018 Source Foundry Authors (MIT License).
Based on Bitstream Vera Sans Mono (Copyright (c) 2003 by Bitstream, Inc.)
and DejaVu (public domain).
See `internal/fonts/LICENSE.md` for the full license texts.

--------------------------------------------------------------------------------
6. Gotta Symbols (`internal/fonts/GottaSymbols.ttf`) — SIL OFL 1.1 + MIT
--------------------------------------------------------------------------------
Subset of Cascadia Code (Copyright (c) 2019 - Present Microsoft Corporation,
SIL Open Font License Version 1.1) patched with Nerd Fonts glyphs
(Copyright (c) 2014 Ryan L McIntyre, MIT License).
See `internal/fonts/LICENSE-SYMBOLS.md` for full license texts.

--------------------------------------------------------------------------------
7. Lucide Icons & Simple Icons (`internal/icons/packs/lucide/`) — ISC / CC0 1.0
--------------------------------------------------------------------------------
- Lucide Icons: ISC License (portions Copyright (c) 2013-2022 Cole Bemis;
  Copyright (c) 2022 Lucide Contributors).
- Simple Icons file-type brand icons: CC0 1.0 Universal.
See `internal/icons/LICENSE.md` for full license texts.

--------------------------------------------------------------------------------
8. herdr Agent-Detection Rules (`internal/agentrules/rules/`)
--------------------------------------------------------------------------------
Agent-detection TOML definitions fetched from https://herdr.dev/agent-detection/
via `scripts/refresh-agent-rules.py` and compiled into `internal/agentrules/rules.json`.

--------------------------------------------------------------------------------
9. herdr Core (`hc`, `herdr-core`) — Apache-2.0 (Optional Packaging)
--------------------------------------------------------------------------------
Not checked into this repository. Optional `-with-hc` installers packaged by
`scripts/build-release.sh` bundle `hc.exe` and Linux `herdr-core` binaries
alongside herdr core's own upstream `LICENSE` and `THIRD-PARTY-NOTICES`.

--------------------------------------------------------------------------------
10. Direct Go Module Dependencies
--------------------------------------------------------------------------------
- `github.com/pkg/sftp` — BSD-2-Clause
- `golang.org/x/crypto`, `golang.org/x/image`, `golang.org/x/net`,
  `golang.org/x/sys`, `golang.org/x/text` — BSD-3-Clause
- `github.com/ebitengine/purego` — Apache-2.0
- `github.com/go-text/typesetting` — Unlicense / MIT / BSD-3-Clause
- `github.com/kr/fs` — BSD-3-Clause
