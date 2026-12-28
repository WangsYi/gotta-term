## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **新增集中式代理登录、服务商、模型与方案管理（类 Magpie，覆盖本机 / WSL / SSH）**：
  - 新增 `internal/agentcfg` 配置引擎，内置 **23 个常见代理的配置规范**（Pi、Claude Code、Codex CLI、OpenCode、Gemini CLI、Qwen、Kimi、Cursor、Copilot、Amp、Cline、Crush、Aider、Goose、Continue 等）与 **10 个一键服务商预设**（OpenAI、Anthropic、DeepSeek、OpenRouter、GLM、Kimi、MiniMax、Qwen、Ollama、LiteLLM / 自定义）。
  - 提供无损往返编解码（保留未知字段、注释与原有 `hooks` / `mcpServers` / TOML 表）：支持 Pi（`models.json` + `settings.json`）、Claude Code（`settings.json`）、Codex CLI（`config.toml` + `auth.json`）、OpenCode（`opencode.json`）、Gemini CLI（`settings.json`）及通用 JSON 代理；支持在线拉取 `/v1/models` 自动去重合并、掩码 API Key 编辑、原子写入与 `.bak` 自动备份（本地 `0600` 权限）。
  - 新增 Magpie 式 **全局方案（Profiles）**，支持一键跨代理切换默认模型与服务商；保存后可一键重启运行中的相关会话。
- **新增统一多 Provider Auth 凭据管理**：
  - 统一解析 **Pi / OpenCode / Kimi / Qwen / Claude / Codex / Gemini** 及通用多服务商 `auth.json` / 凭据文件（仅读取元信息，绝不回显 Token/Key 明文），自动识别秒/毫秒过期时间与有效/已过期状态，支持自动换行显示并**单项原子移除**（保留同一文件内的其他已登录服务商）。
  - 服务商卡片自动联动显示 `OAuth` / `OAuth · 已过期` 徽章；代理卡片新增一键 **登录**（在对应环境分屏终端拉起原生 CLI 登录流程）。
- **修复 Windows UTF-8 BOM 配置文件解析**：
  - 统一剥离记事本 / PowerShell 5.1 写入的 UTF-8 BOM（`\xef\xbb\xbf`），避免 `auth.json` 与 `config.toml` 首行解析失败。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Added centralized Magpie-style Agent Auth, Provider, Model & Profile manager (Local / WSL / SSH)**:
  - New `internal/agentcfg` engine with declarative specs for **23 coding agents** and **10 one-click provider presets** (OpenAI, Anthropic, DeepSeek, OpenRouter, Zhipu GLM, Kimi, MiniMax, Qwen, Ollama, LiteLLM/Custom).
  - Lossless codecs preserving unknown fields, comments, hooks, MCP configs, and unrelated TOML tables for Pi, Claude Code, Codex CLI, OpenCode, Gemini CLI, and generic JSON agents. Includes `/v1/models` live discovery & dedup, masked API key editing, atomic writes with `.bak` backups (`0600` perms locally), and Magpie-style cross-agent **Profiles** plus one-click restart of running sessions.
- **Added multi-provider Auth management across Pi, OpenCode, Kimi, Qwen, Claude, Codex, Gemini & generic JSON stores**:
  - Safely extracts provider name, auth type (`OAuth` / `Key` / `Token`), account label, and expiry status without ever exposing raw tokens/keys. Displays wrapping status pills with re-login and atomic single-provider removal, and links `OAuth` / `OAuth · Expired` badges directly onto matching provider cards.
  - Added quick per-card Login action opening the native CLI login flow in a split terminal on the target environment.
- **Fixed UTF-8 BOM parsing for Windows-edited configs**:
  - Automatically strips leading UTF-8 BOM (`\xef\xbb\xbf`) written by PowerShell 5.1 / Notepad so `auth.json` and `config.toml` parse reliably.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
