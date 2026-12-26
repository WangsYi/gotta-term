## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **全工作区流畅动效与微交互体验升级**：
  - 统一扩展事件驱动、零空转帧耗且自动遵循系统 `ReduceMotion` 的动效体系，新增弹簧滑动激活底板（左侧活跃会话、右侧检查器 `文件/Git/性能` 及图标标签、概览 KPI 筛选卡、`/resume` 目录范围切换、模型选择器代理栏、交付物及版本胶囊）。
  - 工作周期、推理、工具详情、执行计划、Diff 摘要与侧栏折叠箭头全面改为原地平滑旋转（0°↔90° / 0°↔180°）+ 滑入淡出展开，同时保持第 0 帧即点即响应。
  - 上下文圆环、百分比、Token/TTFT/TPS、Git 变更数、项目/代理数量、搜索匹配计数支持平滑插值与数字滚动跳变；悬浮「回到底部」按钮、对话内搜索栏、`/` `$` `@` `/resume` 浮层、模型选择器气泡、通知条与图片灯箱均配备轻快入场/退场过渡与悬停/按压反馈。
  - 缓存本地代理探测结果（5 秒 TTL），消除模型选择器动效期间每帧重复扫描本地路径造成的卡顿。
- **远端守护进程升级恢复修复**：
  - 修复点击远端 daemon 升级重启后持续报错 `agentproto: session closed` 的问题：升级重连后自动强制 reattach 并恢复同主机所有标签与分屏；发送消息命中已关闭会话时自动重建恢复并重发当前消息（远端旧会话不可恢复时支持平滑回退新建）。
  - 修复结构化代理会话标签页在底层 daemon 升级或进程退出时被误自动关闭的问题，保留完整对话记录与草稿等待恢复。
- **流式输出换行防闪烁**：
  - 在同帧布局阶段同步完成贴底滚动对齐（覆盖流式文本换行、视口高度变化与输入框增高），消除换行时的 1 帧画面跳动；流式 Markdown 解析跳过尾部未闭合的块级前缀（`-` / `##` / `1.` / ```` ``` ````），避免文本短暂粘连上一段引发“文字飞跳”。
- **文件夹选择器交互优化**：
  - 支持单击文件夹直接进入下一级目录（保留右侧轻微 `>` 视觉提示，右键操作菜单不触发进入），并增加 `browseSeq` 防止异步目录切换竞态。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fluid animations & micro-interactions across the workbench**:
  - Expanded Gotta's event-driven, zero-idle-CPU, `ReduceMotion`-aware motion system with spring-gliding active indicators across the sidebar session tree, right inspector (`Files`/`Git`/`Perf` & icon tabs), Overview KPI cards, `/resume` scope toggle, Model Picker agent rail, and Artifacts/version chips.
  - Upgraded work-cycle, reasoning, tool detail, plan, diff summary, and sidebar disclosures to smooth in-place rotating chevrons (0°↔90° / 0°↔180°) with slide+fade reveals that stay clickable on frame 0.
  - Added rolling numeric transitions for context `%`, token/TTFT/TPS counters, Git/project/agent/match badges, smooth arc interpolation on the context ring, crisp enter/exit motion for the floating Jump-to-Bottom pill, Find bar, inline `/`/`$`/`@`/`/resume` popups, Model Picker popover, toast footer, and Image Lightbox, plus smooth hover/press feedback.
  - Added a 5s TTL cache for fallback local agent binary resolution in `AgentSessionPane.targetAgents` to eliminate per-frame filesystem `os.Stat` overhead while animating the Model Picker.
- **Remote daemon upgrade recovery & `session closed` auto-recovery**:
  - Fixed persistent `agentproto: session closed` errors after upgrading a remote daemon: reconnect now force-reattaches and recovers all tabs/splits for that host, and submitting into a closed session automatically recovers/recreates the session (with fresh-session fallback when remote resume fails) and replays the prompt.
  - Prevented structured `*AgentSessionPane` tabs from auto-closing on daemon restart or process exit so conversation history and drafts stay intact.
- **Streaming line-wrap anti-flicker**:
  - Synced same-frame `ScrollIntoView(ScrollEnd)` on revision, viewport height, and composer length changes to eliminate 1-frame scroll jumps during line wraps; guarded partial trailing streaming Markdown block prefixes (`-`, `##`, `1.`, ```` ``` ````) so text no longer jumps between paragraphs mid-stream.
- **Folder picker single-click navigation**:
  - Clicking a directory row now enters it directly (retaining a subtle right chevron affordance while keeping right-click menus non-navigating), guarded by `browseSeq` against async race conditions.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
