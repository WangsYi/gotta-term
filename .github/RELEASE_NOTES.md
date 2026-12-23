## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 特性与说明
- 基于 Go、MyGo 原生 UI 与内置 Windows Terminal ConPTY（`conpty.dll` / `OpenConsole.exe`）及 `libghostty-vt` 构建的 Windows 10/11 原生终端。
- **结构化多代理工作台**：统一接入 ACP / Pi RPC / Claude Stream-JSON / Codex RPC，支持项目-会话层级侧栏（可选按机器分组）、悬浮毛玻璃设置弹窗与平滑过渡动画。
- **AG-UI 原生交互卡片与共享状态**：内置按会话 `gotta-ui` MCP 桥接（默认开启），支持 8 类原生 MyGo 组件、阻塞式交互表单、可编辑 HITL 命令审批，以及右侧独立 `状态`（RFC 6902 Patch 双向同步）抽屉。
- **代理环境与 Token 优化**：支持本机 / WSL / SSH 代理安装方式识别、最新版本检测（npm 优先规避 GitHub 限流）与一键升级，过滤 POSIX shell 内建命令误报；补齐 `agy` 原始 CLI 的 `--resume` / `--continue`。
- 兼顾结构化命令块与全屏 TUI / 备用屏体验，内置编码 Agent 检测规则及 OSC 7501 状态协议。
- **内置自动更新**：设置 → 关于页内置 **Stable / Beta** 双渠道切换、ETag 缓存、Atom 降级、断点续传、可选 HTTPS 镜像、下载就绪后手动重启安装，并基于 `SHA256SUMS.txt` 强制校验。
- **多套设计系统主题包**：内置 8 套深浅双色设计系统主题包（Sunbeam、Fluent 2、Frostyard、Material 3、shadcn、Nuxt UI、Mint、Tern，共 16 套且全部通过 WCAG AA 对比度校验）。切换主题包时不仅切换配色，还同步切换**控件几何形态**（模态框/卡片/控件/徽章圆角、边框与无边框 tonal 分层、阴影、间距、滚动条、5 类开关、5 类分段控件、5 类标签与导航指示条）；主题选择器卡片内附微型控件轮廓预览。
- **默认 UI 字体升级**：由 Inter 更换为 **Geist v1.10.0**（Vercel，5 个静态字重，SIL OFL 1.1），并优化中文回退链（优先 `PingFang SC` / `HarmonyOS Sans SC` / `MiSans` / `Noto Sans SC` 再回退 `Microsoft YaHei UI`，按系统已装字体渲染且不膨胀安装包）；**Fluent 2** 主题默认优先采用 Windows 11 原生 **Segoe UI Variable Text**。
- **独立 BTW / 子代理对话窗格与多子代理并发面板**：主时间线改为 `30px` 单行启动条（窄分屏自动折叠多余徽章防溢出）；新增按能力门控（`SideChat` / `SubagentInspect` / `SubagentChat`）的独立 `SideThreadPane` 与双列响应式 `SubagentsBoardPane`（支持 `全部 / 运行中 / 已完成 / 出错` 筛选）。Codex 支持 `thread/read` 拉取真实子代理记录并可直接向子代理追问；ACP / Claude / Pi 诚实标为只读详情。
- **多 BTW 会话支持**：同一主会话下支持多个相互独立的 `/btw` 旁路对话（独立句柄与 `threadId`、稳定创建顺序、各自独立草稿），将标题行与 `BTW` 标签切换条合并为单行 `36px`（消除重复标题并增加对话高度），提供顶部角标菜单、`+` 新建、`×` 单独关闭释放句柄与拆分弹出并排对照。
- **修复守护进程会话下的 BTW / 子代理代理与钩子刷屏**：补齐 `Snapshot.SideThreads` 与 `gotta-daemon` 的 `side_open` / `side_send` / `side_close` / `sub_refresh` / `sub_send` 代理转发，修复实机 Codex 与支持 `fork` 的 ACP 会话无法持续 `/btw` 与子代理追问的问题（旧版 daemon 会给出明确重启提示，区分 BTW 只读提示与子代理只读提示，并补上 `item/completed` 文本兜底）；过滤 Codex 常规 `hook/started` 与成功 `hook/completed` 刷屏，仅在失败/阻塞/拒绝时提示。
- **聊天宽度 5 级可调（最大铺满）**：新增 `appearance.chat.width` 配置（`窄 680` / `标准 780` / `宽 960` / `超宽 1200` / `铺满 100%`），在 **外观 → 窗格与窗口 → 聊天宽度**（支持搜索）与聊天底部状态栏右侧均可一键切换。
- **多引擎语音输入与小米遥控器 2 Pro（RC003）支持**：新增纯 Go（`CGO_ENABLED=0`）`internal/voice/` 语音模块与 **设置 → 语音** 页面；默认采用 **Windows 系统语音输入（`Win+H`）零配置托底**（未配置密钥或本地模型时自动回退），同时支持按需切换 **豆包流式 ASR 2.0**、**硅基流动 `SenseVoiceSmall`**、**OpenAI 兼容（含 Groq / 自建 Whisper）** 及 **本地离线 `sherpa-onnx` + `SenseVoiceSmall INT8`**（一键下载至 `%APPDATA%\gotta\voice\`），可选 LLM 编程术语润色、结束录音后「仅插入 / 直接发送」切换、底部输入框麦克风按钮与悬浮波形胶囊；内置纯 Go IMA/DVI ADPCM 解码器、ATVV 协议状态机、RC003 配对检测（tooltip 含 3 步配对指南）与确认键发送回调（待配对真机后接入 WinRT BLE 传输层）。
- **独立对话字号设置**：新增 `appearance.chat.font_size`（默认 `13`，范围 `10–28`，步进 `1`），与全局 UI 缩放、终端字号、编辑器字号解耦；可在 **设置 → 外观 → 窗格与窗口 → 对话字号**（支持搜索）及会话底部状态栏宽度按钮旁快捷调节，等比覆盖正文、Markdown、表格（列宽自适应）、代码块、流程图、审批卡片及 BTW / 子代理独立窗格。
- **TTFT / TPS / 耗时 / 缓存命中率实时统计**：在 `agentproto` 事件流中统一记录首字延迟（区分思考与首正文）、纯模型生成时长（剔除并发工具耗时与人工审批等待）、精确输出速度（Codex 累计差值与延迟上报原地升级、Claude `duration_api_ms` / `duration_ms`、Pi `turn_end` 多步累加且不与 `get_session_stats` 混计）、流式阶段 `~` 估算及兼容两套计费口径的缓存命中率，随 `Snapshot.Metrics` 透传 `gotta-daemon`；底部状态栏紧凑显示 `820ms · 50 t/s`，悬停 tooltip 展示完整明细与会话均值。
- **修复流式输出时工具调用无法折叠与后台探测挂起**：修复输出期间 `maxChanged` 吞掉用户上滚检测导致刚按下鼠标就被拉回底部的问题，为工作周期/子组/思考/工具行补充稳定 `.Key(...)` 并固定 spinner 占位避免兄弟元素 ID 抖动吞掉点击，点击回调改为读取最新折叠状态；同时为 `daemonMgr` 环境与模型探测引入可随 `CloseSources()` 取消的 context，并在单测中禁用真实 OS 探测，根治 Windows 子进程句柄泄漏引发的测试/CI 挂起。
- **Orca 风格快速新建浮层与默认临时项目**：新建会话改为居中毛玻璃浮层（不再新建多余的「新建会话」标签页），默认锚定当前聚焦项目；无活动会话且无项目时默认落入本机 `~/gotta-scratch`（显示为 **临时**，仅在有会话时出现在侧栏）。列表直接一键启动 **终端** 或已检测代理（双模代理保留协议徽章与独立 `CLI` 按钮），移除启动前冗长参数配置与重复的「选择此目录 / 启动」步骤；文件夹选择器改为单步启动并补充右键菜单（新建子文件夹、重命名、删除、设为工作目录、复制路径、在资源管理器中显示）。
- **Orca 风格输入框预测提示（`Tab` 采用）**：新增 `appearance.chat.prompt_suggestions`（`auto` 默认 / `llm` / `off`），按优先级采用代理原生事件（如 Claude `prompt_suggestion`）> 可选轻量 LLM（仅发最近 1–2 轮摘要，复用语音润色凭据，不破坏主会话前缀缓存）> 零成本本地规则（报错 / 改文件未测 / 测试通过 / 待办计划 / 提问）。空输入框内淡色预览，按 `Tab` 采用、`Escape` 仅在本轮忽略；设置 → 外观新增分段切换。
- **恢复左下角独立代理列表**：在侧栏下方恢复可折叠的 `代理` 分组（保留顶栏概览角标、仅显示活动会话筛选与设置页集成）。
- **修复小米遥控器 2 Pro（RC003）BLE 检测并接通纯 Go ATVV GATT 监听**：原 `BluetoothFindFirstDevice` 仅枚举经典蓝牙，导致已配对的 BLE 遥控器（`小米蓝牙语音遥控器` / `VID 2717 PID 32B8`）检测失败；现优先通过 `setupapi.dll` + `cfgmgr32.dll` 枚举 BLE `ATVV` GATT 接口（`AB5E0001`）与 `BTHLE` 设备节点并读取实时电量与连接状态，同时新增纯 Go `OpenRC003ATVV` 免管理员直连订阅 `AB5E0003`/`AB5E0004` 通知（复用包级 callback、`RtlMoveMemory` 读取事件缓冲）并接入语音转写管线。
- **`@` 路径智能补全**：会话输入框输入 `@` 实时弹出模糊匹配路径列表（本机/WSL 异步 15s 缓存索引，SSH 异步目录读取），支持实心蓝文件夹图标继续下钻与文件补全插入。
- **图标优先 UI 精简与快捷键修正**：语音按钮移至圆形发送键正左侧，移除发送键旁常显的 `Ctrl+↵` 文案并整合进 tooltip（修正 `gotta.agent.steer_hint` 为 `Ctrl+Enter`）；会话右上角操作栏（`BTW`/分叉/移交/原始终端）及 BTW / 子代理窗格「主会话」返回按钮精简为纯图标 + tooltip。
- **Git 删除文件 diff 修复**：点击已暂存或未暂存的删除文件时正确打开删除 diff（不再误报文件不存在），二进制已删除文件给出明确提示，右键菜单对已删除文件隐藏「打开文件」。
- **Markdown 表格裁剪修复**：修复表格在 `ScrollHorizontal` 内误测导致的表头半宽、上下空白及裁剪问题，改为按单元格实测宽度并补充竖向列分隔线。
- **Codex 0.179.0 与全代理能力增强**：全面支持 Codex `thread/compact/start`、`turn/steer`、`/btw`（临时只读分叉 `excludeTurns: true`）、原生 `/fork`、`/review`、`/goal`、`/revert`、`/rename`、`/shell`、`/skills`、`/plugins` 及 `$` 技能/插件/应用结构化补全；移除 `/` 弹窗 7 条截断限制（完整展示 `agy` `/swarm`、`/teamwork` 等全部 25 个命令并支持滚动），支持 ACP `session/fork`、Claude `parent_tool_use_id` 嵌套子代理步骤及 Pi `extension`/`skill` 来源徽章；升级子代理、`BTW`、代码审查、钩子卡片与目标胶囊 UI。
- **侧栏与设置结构精简**：移除无用的「产物（Artifacts）」功能与侧栏底部「代理」抽屉；清理侧栏顶部 4 条文字入口（「新建会话」复用顶部 `+` 按钮、「概览」移至顶部带实时角标的图标按钮、「MCP 服务」与「代理与机器」内嵌至设置弹窗，其中「代理与机器」采用单行分组下拉选择器适配多台 SSH 主机）。
- **状态栏图标化与视觉统一**：底部状态栏及侧栏页脚改为紧凑图标优先布局，项目分组标题新增「仅显示活动会话」筛选按钮；文件管理器与 Git 选择器的文件夹图标统一为侧栏同款实心风格并补充明暗切换图标；修复 `TestGitPanelNotRepo` 与 `TestSettingsThemeGridRendersAdeberryFullWidth` 两项 CI 测试。
- **交互修复**：修复会话面板及终端块视图在贴底滚动模式下右键菜单弹出到窗口顶部的问题（规避 MyGo `scrollY` 未钳制问题），以及 `SyncWithOS` 在无窗口测试环境下死锁的问题。
- 窗格顶部中央悬停才显示的无遮挡控制条、可自定义分屏分割线（`[appearance.panes]`），以及联动本地 / WSL / 复用 SSH·SSHFS 的文件浏览器（`Alt+1`）、代码编辑器与 Git 面板（`Alt+2`）。
- 安装完成页默认**不勾选**创建桌面快捷方式。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### Highlights (English)
- Native Windows 10/11 ConPTY terminal built in Go on MyGo (`libghostty-vt`, bundled `conpty.dll` & `OpenConsole.exe`).
- **Structured agent workbench**: Unified ACP / Pi RPC / Claude Stream-JSON / Codex RPC sessions; Project-Session sidebar (optional machine grouping), floating blurred Settings modal, and smooth transitions.
- **AG-UI native Generative UI & Shared State**: Per-session `gotta-ui` MCP bridge (enabled by default) powering 8 native MyGo widget primitives, blocking interactive forms, Editable HITL command approvals, and an independent right-side `State` drawer with RFC 6902 patch sync.
- **Agent tooling & token efficiency**: Local / WSL / SSH install-method detection, latest-version checks (npm-first to avoid GitHub rate limits), one-click upgrades, POSIX shell builtin filtering, and `agy` raw-CLI `--resume` / `--continue` flags.
- Structured command blocks alongside full-screen TUI & alt-screen compatibility, plus coding-agent rules and OSC 7501 detection.
- **Built-in auto-updater**: Settings → About inline **Stable / Beta** channels, ETag caching, Atom fallback, resumable Range downloads, optional HTTPS mirror, download-then-restart staging, and mandatory `SHA256SUMS.txt` verification.
- **Switchable design-system theme packs (real control styles)**: 8 paired Dark+Light packs (Sunbeam, Fluent 2, Frostyard, Material 3, shadcn, Nuxt UI, Mint, Tern — 16 themes, all WCAG AA contrast verified). Switching packs now transforms **actual widget styling** (radii, borders vs borderless MD3 tonal cards, shadows, spacing, scrollbars, 5 switch archetypes, 5 segmented-control archetypes, and 5 tab/nav indicator styles), with live miniature control previews inside each swatch card.
- **Upgraded default UI typography**: Replaced Inter with bundled **Geist v1.10.0** (Vercel, 5 static weights, SIL OFL 1.1) and refined the CJK fallback order (`PingFang SC` / `HarmonyOS Sans SC` / `MiSans` / `Noto Sans SC` before `Microsoft YaHei UI`, using system-installed CJK fonts without bloating the installer), while **Fluent 2** defaults to native Windows 11 **Segoe UI Variable Text**.
- **Detached BTW & subagent panes + Multi-Subagent Board**: Replaced bloated inline subagent/BTW blocks with compact `30px` launch strips (adaptive icon-first layout in narrow splits); added capability-gated (`SideChat` / `SubagentInspect` / `SubagentChat`) `SideThreadPane` and a 2-column responsive `SubagentsBoardPane` with `All / Running / Done / Errors` filters. Codex supports `thread/read` transcript loading and direct subagent follow-ups; ACP / Claude / Pi honestly stay read-only.
- **Multiple concurrent BTW sessions**: Supports multiple isolated `/btw` side conversations per session (distinct handles & `threadId`s, stable creation order, per-thread drafts), merging the BTW header and tab switcher strip into a single `36px` row (removing duplicate titles and reclaiming vertical space), with an action-bar count menu, `+` new, `×` close (releasing only that thread's handle), and split/pop-out side-by-side viewing.
- **Daemon proxy fix for BTW/subagents & quiet Codex hooks**: Synced `Snapshot.SideThreads` and added `side_open` / `side_send` / `side_close` / `sub_refresh` / `sub_send` forwarding in `gotta-daemon` so real Codex and fork-capable ACP sessions support persistent multi-turn `/btw` and subagent messaging (with clear upgrade hints for older daemons, distinct BTW read-only hint, and `item/completed` text fallback). Suppressed routine Codex `hook/started` and successful `hook/completed` spam from the chat timeline while keeping failed/blocked/denied hook alerts visible.
- **5-level adjustable chat width (up to full pane)**: Added `appearance.chat.width` (`Narrow 680` / `Normal 780` / `Wide 960` / `XL 1200` / `Full 100%`) accessible from **Settings → Appearance → Panes & Window → Chat width** (searchable) and a quick-cycle button on the chat status bar.
- **Multi-provider voice input & Xiaomi Remote 2 Pro (RC003) foundation**: Added a pure-Go (`CGO_ENABLED=0`) `internal/voice/` module and **Settings → Voice** page. Defaults to zero-config **Windows Voice Typing (`Win+H`)** fallback (auto-invoked when no key or local model is configured), with selectable **Doubao ASR 2.0**, **SiliconFlow `SenseVoiceSmall`**, **OpenAI-compatible (incl. Groq / self-hosted Whisper)**, and **local offline `sherpa-onnx` + `SenseVoiceSmall INT8`** (one-click download), optional LLM coding-term polish, toggleable Insert vs Send on release, composer mic button + floating waveform HUD, pure-Go IMA/DVI ADPCM decoder, ATVV state machine, RC003 pairing probe (3-step guide in tooltip), and confirm-key submit hook (ready for live WinRT BLE adapter once paired).
- **Independent chat font size**: Added `appearance.chat.font_size` (default `13`, range `10–28`, step `1`), decoupled from UI text scale, terminal, and editor fonts; adjustable from **Settings → Appearance → Panes & Window → Chat font size** (searchable) and a compact pill next to the chat width button on the status strip. Scales prose, Markdown, tables (with adaptive column widths), code blocks, diagrams, approval cards, and detached BTW/subagent panes proportionally.
- **Live TTFT / TPS / latency / cache hit metrics**: Unified per-turn telemetry in `agentproto` (`Snapshot.Metrics`, forwarded through `gotta-daemon`) tracking TTFT and first-visible-text latency, active streaming duration (excluding concurrent tool calls and human approval waits), exact TPS (Codex cumulative deltas with late-report upgrade, Claude `duration_api_ms` / `duration_ms`, Pi multi-step `turn_end` accumulation without double-counting `get_session_stats`), `~` streaming estimates when usage tokens aren't reported yet, and dual-convention cache hit rate. Displayed compactly on the status strip (e.g. `820ms · 50 t/s`) with a detailed breakdown and rolling session average in its tooltip.
- **Streaming tool-call collapse fix & cancellable background probes**: Fixed streaming `maxChanged` swallowing user scroll-up detection (which yanked the viewport away from tool headers mid-click), keyed work-cycle/sub-group/thought/tool rows with a stable spinner slot to prevent sibling-ID churn from dropping presses, and read live map state inside click handlers. Added a cancellable `daemonMgr` probe context closed by `CloseSources()` and disabled real OS probes in `newWS` unit tests, eliminating lingering Windows subprocess pipe handles that hung CI.
- **Orca-style Quick Launch modal & default scratch project**: New Session now opens as a centered blurred overlay without creating an extra tab, anchored to the focused project or local `~/gotta-scratch` (displayed as **Scratch**, appearing in the sidebar only while it holds sessions). Click **Terminal** or any detected agent to launch directly (dual-mode agents expose a dedicated `CLI` chip); streamlined the embedded folder picker to single-step launch with rich file-manager right-click actions (new subfolder, rename, delete, set working directory, copy path, reveal).
- **Orca-style composer prompt suggestions (`Tab` to accept)**: Added `appearance.chat.prompt_suggestions` (`auto` default / `llm` / `off`) preferring native agent events (e.g. Claude `prompt_suggestion`) over an optional lightweight LLM call (last 1–2 turns only, reusing voice polish credentials without invalidating main session prompt cache) and zero-token local heuristic rules (errors, edits without tests, passing tests, pending plans, questions). Empty composers render dimmed inline predictions (`Tab` accepts, `Escape` dismisses for that turn), configurable in Settings → Appearance.
- **Restored bottom-left Agents list**: Restored the collapsible standalone **Agents** section in the lower-left sidebar while keeping the header Overview badge, active-only filter, and Settings-integrated hubs.
- **Xiaomi Remote 2 Pro (RC003) BLE detection fix & pure-Go ATVV GATT listener**: Replaced Classic-Bluetooth-only discovery with `setupapi.dll` + `cfgmgr32.dll` BLE enumeration (`ATVV` GATT interface `AB5E0001` + `BTHLE` devnodes) reading live friendly name, connection state, and battery level, and added a pure-Go (`CGO_ENABLED=0`) `OpenRC003ATVV` client that subscribes to `AB5E0003`/`AB5E0004` notifications (zero WinRT/admin/external helpers) wired into the voice transcription pipeline.
- **`@` smart path autocomplete**: Typing `@` in the agent composer pops up fuzzy-ranked path suggestions (15s cached async local/WSL index, async SSH `ReadDir`), with sidebar-matched solid blue folders that drill down cleanly.
- **Icon-first UI polish**: Moved the composer mic button immediately left of the circular Send button, moved the `Ctrl+Enter` steer hint into the Send tooltip (fixing stale `Shift+Enter` copy), and converted session top-right actions (`BTW`/Fork/Handoff/Raw Terminal) and BTW/subagent back buttons to icon-only ghost controls with tooltips.
- **Git deleted-file diff fix**: Clicking staged or unstaged deleted files in the Git panel now opens the deletion diff instead of failing with file-not-found, handles binary deletions cleanly, and hides "Open File" in the context menu for deleted entries.
- **Markdown table clipping fix**: Fixed `ScrollHorizontal` mis-measurement that caused half-width headers and top/bottom dead padding/clipping by measuring exact cell widths, using `AlignItems(ui.Start)`, and adding vertical column dividers.
- **Codex 0.179.0 & multi-agent parity**: Full Codex support for `thread/compact/start`, `turn/steer`, `/btw` (ephemeral read-only fork with `excludeTurns: true`), native `/fork`, `/review`, `/goal`, `/revert`, `/rename`, `/shell`, `/skills`, `/plugins`, and structured `$` skill/plugin/app mentions; removed the 7-item cap in the `/` popup (scrollable list showing all 25 `agy` commands including `/swarm` and `/teamwork`); added ACP `session/fork` & subagent cards, Claude `parent_tool_use_id` nested subagent steps, Pi command `source` badges, and rich Subagent/BTW/Review/Hook cards with an active Goal pill.
- **Streamlined sidebar & Settings integration**: Removed the unused Artifacts feature and bottom Agents drawer; cleared the 4 top sidebar text rows (New Session reuses the header `+` button, Overview moved to a header icon with a live badge, and MCP Hub & Agents/Machines moved into Settings with a single-row grouped machine dropdown that scales cleanly to 20+ SSH hosts).
- **Icon-first chrome & unified icons**: Iconified the status bar and sidebar footer, added an active-sessions-only filter toggle to the Projects header, unified Explorer/Git folder icons with the sidebar's solid filled style (plus Sun/Moon icons), and fixed `TestGitPanelNotRepo` & `TestSettingsThemeGridRendersAdeberryFullWidth`.
- **Fixes**: Fixed chat and terminal right-click context menus jumping to the top edge when pinned to the bottom (working around MyGo's unclamped `scrollY`), and guarded `mygo.Theme.IsDark()` when running without a live window.
- Unobtrusive hover-only pane controls, customizable split dividers (`[appearance.panes]`), Explorer (`Alt+1`), Code Editor, and Git panel (`Alt+2`) over Local, WSL, and multiplexed SSH/SSHFS.
- Installer keeps desktop shortcut **unchecked by default**.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
