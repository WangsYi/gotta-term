## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **重构「设置 → 代理与机器」为三标签页工作台**：
  - 拆分为 `代理与登录`、`服务商池`、`本地网关` 三个独立滚动主从视图，精简机器栏并加入可点击网关状态胶囊与 3 档路由切换卡片（`原生` / `直连` / `网关`）。
  - `服务商池` 内置可搜索 `models.dev` 模型管理面板（移除「全部添加」30 个与列表 40 个上限）；`本地网关` 展示运行状态、端口、可隐藏/复制/重置的虚拟 Token、5 项指标卡片、代理路由矩阵及无密钥请求日志。
- **统一抽象多模型分工角色（主模型 / 副模型 / 顾问 / 推理）**：
  - 在全局服务商池抽象 `快速 / 轻量`、`子代理`、`顾问 / 审查`、`推理 / 规划` 四个通用槽位，按语义精准同步到各 Agent 原生配置（旧版 `small_model` 自动迁移）。
  - 新增 `Oh My Pi (omp)` CLI 支持与 Kimi Code (`~/.kimi-code/config.toml`)、`omp` (`models.yml` + `config.yml`)、Continue (`config.yaml`)、Mistral Vibe (`config.toml`) 无损编解码器。
  - 修复 MiniMax Code 顾问配置为真实 `defaultAdvisor.{enabled, model, thinking.effort, contextWindow}` 并补齐 `advisor:` 策略配置界面；完整支持 `omp` 8 个 `modelRoles`、Kimi `[secondary_model]`、OpenCode `small_model`、Claude Code `subagent/haiku/sonnet/opus` 及 Codex `review_model`。
- **输入框模型选择器升级（角色切换 + 连续思考强度滑块 + 权限模式）**：
  - 弹窗右侧顶部新增当前 Agent 的角色切换胶囊（如 MiniMax `主模型 | 顾问`、`omp` 全部 9 角色），可直接切换并异步持久化各角色模型与独立思考强度（MiniMax `defaultAdvisor.thinking.effort`、Kimi `default_effort`、`omp` `model:<effort>`）。
  - 思考强度选择条重设计为带内部刻度点的连续填充进度条滑块，随角色配色联动并支持悬停预览。
- **补齐 MiniMax Code 0.9.2 ACP 扩展与 CLI 启动参数**：
  - `driver_acp.go` 接入 `initialize._meta` 扩展探测、`_permission` 独立权限模式切换（弹窗底部下拉胶囊）、原生 `mcode/session/btw`、`mcode/session/steer`、`mcode/session/goal/*` 及 `goal_update` / `delegation_update` / `queue_update` 推送。
  - `agentcli` 补齐 `--advisor`、`--mode`、`--ptc` / `--no-ptc`、`--profile` 启动参数。
- **体验优化**：默认对话字号由 `13` 调整为 `15`（不影响 UI 控件字号，仍可在设置与状态栏独立调整）。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Redesigned Settings → Agents & Machines as a 3-tab hub**:
  - Split into master-detail `Agents & Login`, `Provider Pool`, and `Local Gateway` tabs with a compact machine picker, clickable gateway status pill, and 3-way routing cards (`Native` / `Direct` / `Gateway`).
  - Added an inline searchable `models.dev` model manager in `Provider Pool` (removing the 30-model "Add all" and 40-item display caps) and a live `Local Gateway` console with masked/copy/regenerate virtual token, KPI tiles, agent routing matrix, and secret-free request logs.
- **Unified canonical model roles across coding agents**:
  - Added 4 canonical pool slots (`fast`, `subagent`, `advisor`, `reasoning`) mapped declaratively to each agent's native keys (auto-migrating legacy `small_model`).
  - Added `Oh My Pi (omp)` CLI detection and lossless codecs for Kimi Code (`.kimi-code/config.toml`), `omp` (`models.yml` + `config.yml`), Continue (`config.yaml`), and Mistral Vibe (`config.toml`).
  - Fixed MiniMax Code to use its real `defaultAdvisor.{enabled, model, thinking.effort, contextWindow}` schema with full `advisor:` policy UI; added all 8 `omp` `modelRoles`, Kimi `[secondary_model]`, OpenCode `small_model`, Claude Code `subagent/haiku/sonnet/opus`, and Codex `review_model`.
- **Upgraded composer model picker (role pills, continuous effort slider, permission mode)**:
  - Added per-agent role selector pills at the top of the model list (e.g. MiniMax `Main | Advisor`, all 9 `omp` roles) that persist role models and per-role thinking efforts asynchronously (`defaultAdvisor.thinking.effort`, `default_effort`, and `omp` `:effort` suffix).
  - Replaced the segmented dot slider with a role-colored continuous filled progress-bar slider featuring visible tick dots inside the filled track.
- **MiniMax Code 0.9.2 ACP extensions & CLI flags**:
  - Added `initialize._meta` extension discovery, independent `_permission` mode switching (dropdown pill in the picker footer), native `mcode/session/btw`, `mcode/session/steer`, `mcode/session/goal/*`, and `goal_update` / `delegation_update` / `queue_update` notifications.
  - Added `--advisor`, `--mode`, `--ptc` / `--no-ptc`, and `--profile` support in `agentcli`.
- **Chat typography**: Increased default conversation font size from `13` to `15` independently of UI chrome sizes.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
