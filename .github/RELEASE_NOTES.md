## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **多方式登录与 GUI 级 API Key 配置**：
  - 为 `MiniMax Code`、`Codex CLI`、`OpenCode`、`Pi`、`Claude Code` 增加声明式 **`登录 ▾`** 下拉菜单，覆盖 OAuth（中国区 / 国际区 / `--no-browser` 无浏览器链接）、设备码登录、TUI `/login`、切换凭据源与退出登录。
  - **MiniMax Code** 支持直接在 GUI 内联输入框设置官方 API Key（密钥仅经由环境变量传入，不写入命令行参数或日志），并显示 `minimaxModelSource` 凭据源标签。
  - 服务商编辑卡片不再截断超过 6 个的模型，全部模型标签自动换行显示；支持一键添加多个自定义服务商（`custom`、`custom-2`…）。
- **接入 `models.dev` 开源服务商目录（333 家 / 10,867 个模型）**：
  - 内置压缩版 `providers.json.gz`（~124 KB，支持离线加载及 `scripts/refresh-providers.py` 构建期刷新），补齐常见厂商默认地址与 `ollama` / `lmstudio` / `vllm` / `litellm` 本地服务预设，并保留 `glm` / `kimi` / `qwen` 旧别名兼容。
  - **`+ 添加服务商 333`** 升级为可搜索内联面板（支持按名称、ID、URL、环境变量过滤与回车直选，协议列与模型数角标对齐），服务商卡片新增 **`目录模型`** 快捷菜单以带入上下文窗口等元数据。
- **全局服务商池 + 内置 Magpie 式本地反代网关**：
  - 设置 → **代理与机器** 新增 **`全局服务商池与本地网关`** 卡片，配置集中存于 `providers.json`（`0600` 原子写 + `.bak` 备份），支持 **一键导入** 与 **一键同步全部**。
  - 内置纯 Go loopback 反向代理（`127.0.0.1:18790`），支持虚拟 Token 鉴权、`/health`、`/v1/models`，以及 **OpenAI Chat / OpenAI Responses / Anthropic Messages** 同协议直通与跨协议流式 / `tool_use` 互转（无密钥日志泄露）。
  - 每个代理卡片新增 **`原生 | 直连 | 网关`** 三段切换开关：切到 **网关** 时仅向代理配置文件写入本地地址与虚拟 Token，绝不泄露真实上游 API Key。
- **Mermaid 图表渲染引擎升级 + 查看原文 + 用户聊天气泡**：
  - 接入纯 Go 零 CGO 的 `pele-go v0.2.0`（支持 33 种 Mermaid 图表），完整解析 CSS 变量适配深/浅色主题并支持点击放大。
  - 图表卡片头部新增 **`查看原文` / `查看图表`** 切换与复制按钮，语法错误时自动回退至高亮原文。
  - 聊天消息中的用户输入改为**右对齐主题色圆角气泡**，悬停引用/复制按钮移至气泡左侧，对话双方一目了然。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Multi-method login & GUI API key configuration**:
  - Added declarative `Login ▾` dropdown menus for `MiniMax Code`, `Codex CLI`, `OpenCode`, `Pi`, and `Claude Code` covering OAuth (China / Global / `--no-browser`), device-code auth, TUI `/login`, credential source switching, and logout.
  - Added an inline masked official API key editor for **MiniMax Code** (key passed strictly via env var, never argv/logs) and `minimaxModelSource` badge display.
  - Provider editor cards now wrap all model chips (no `+N` truncation) and allow adding multiple custom providers (`custom`, `custom-2`, …).
- **Embedded `models.dev` provider catalog (333 providers / 10,867 models)**:
  - Bundled `internal/agentcfg/providers.json.gz` (~124 KB gzipped, refreshed softly via `scripts/refresh-providers.py` during release builds) with default endpoints for major vendors plus `ollama`, `lmstudio`, `vllm`, and `litellm`, keeping legacy `glm` / `kimi` / `qwen` aliases.
  - Replaced the 10-item dropdown with a searchable **`+ Add provider 333`** panel and added a **`Catalog`** quick-add menu per provider card with real context/output metadata.
- **Global Provider Pool & built-in Magpie-style local reverse proxy gateway**:
  - Added the **Global Provider Pool & Gateway** card in **Settings → Agents & Machines**, persisted in `providers.json` (`0600` atomic write + `.bak`), with one-click **Import to pool** and **Sync all**.
  - Added a pure-Go loopback reverse proxy (`127.0.0.1:18790`) with constant-time virtual token auth, `/health`, `/v1/models`, same-protocol SSE passthrough, and **OpenAI Chat / OpenAI Responses / Anthropic Messages** streaming & `tool_use` translation (secret-free request ring buffer).
  - Added per-agent **`Native | Direct | Gateway`** mode switching; Gateway mode writes only the loopback endpoint and virtual token into agent config files, keeping upstream API keys centralized.
- **Upgraded Mermaid diagram rendering, View Source toggle & user chat bubbles**:
  - Switched diagram rendering to pure-Go `pele-go v0.2.0` (33 Mermaid diagram types) with full CSS variable theme resolution for Dark/Light modes and click-to-zoom lightbox support.
  - Added **`Source` / `Diagram`** toggle and copy buttons on diagram headers with automatic syntax-highlighted fallback on parse errors.
  - Styled user chat messages as **right-aligned accent-tinted rounded bubbles** (with hover quote/copy actions to the left) to clearly separate user prompts from assistant replies.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
