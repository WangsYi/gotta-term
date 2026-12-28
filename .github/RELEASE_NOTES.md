## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **新增 MiniMax Code（`mcode` / `@minimax-ai/code`）完整支持（本机 / WSL / SSH）**：
  - 接入 CLI 目录、别名识别（`minimax` / `minimax-code` / `mcode`）、安装与升级检测（`npm` `@minimax-ai/code` 及原生 `mcode update`）、Skill 路径（`.minimax/skills/gotta/SKILL.md`）、`~/.minimax/bin` 搜索路径以及 **ACP 结构化会话**（`mcode acp`）。
  - CLI 启动参数与模型探测按真实 `mcode 0.9.1` / `0.9.2` 实测对齐：使用 `--session <id>` 恢复会话、位置参数 `[prompt]`、`--continue` 与 `--model`；`mcode provider list --json` 探测支持 `custom_provider:` 前缀剥离、对象模型数组解析及末尾日志行过滤。
  - 新增无损 **MiniMax YAML 配置编解码器**（`~/.minimax/config.yaml`）与凭据状态读取（`~/.minimax/auth/auth.json`），支持 `custom_provider` 服务商增删改、模型上下文/输出/视觉/推理参数编辑、`/v1/models` 在线拉取、`defaultModel` 与全局方案切换，并按 `mcode` 原生 Schema 写回（`kind: custom`、`api`、`options.{apiKey,baseURL,authMode}`、`models.<id>.limit.{context,output}`），完整保留注释、未知字段与 `.bak` 备份。
  - 新增专属单色品牌图标（`minimax.svg`）、玫瑰红品牌色、Token 单价估算以及终端窗格识别别名规则（`extras/minimax.json`）。
- **统一顶部项目列表与底部代理面板的会话标题逻辑**：
  - 抽取 `navAgentDisplayMsg` 并让 `sidebarProjects`（打开的会话、后台守护代理、后台守护窗格）与底部代理面板复用同一套 `navAgentTitle` 优先级，修复顶部列表只显示通用标签（如 `Pi`）而未展示真实会话标题的问题。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Added full MiniMax Code (`mcode` / `@minimax-ai/code`) support across Local / WSL / SSH**:
  - Added catalog preset (`minimax` / `minimax-code` / `mcode`), install/update detection (`@minimax-ai/code` & `mcode update`), `~/.minimax/bin` lookup, skill path (`.minimax/skills/gotta/SKILL.md`), and **ACP structured sessions** (`mcode acp`).
  - Verified against real `mcode 0.9.1` and `0.9.2`: aligned CLI flags (`--session <id>`, positional `[prompt]`, `--continue`, `--model`) and `mcode provider list --json` probing (handles `custom_provider:` prefixes, object model arrays, and trailing log lines).
  - Added a lossless **MiniMax YAML config codec** (`~/.minimax/config.yaml`) and safe `auth.json` metadata parsing (`~/.minimax/auth/auth.json`), enabling full Provider/Model/Profile editing, `/v1/models` fetch, and native `mcode` schema rendering (`kind: custom`, `api`, `options.{apiKey,baseURL,authMode}`, `models.<id>.limit.{context,output}`) while preserving comments, unknown fields, and `.bak` backups.
  - Added `minimax.svg` brand icon, accent color, token rate estimates, and terminal screen detection aliases (`extras/minimax.json`).
- **Unified sidebar agent session titles between top Projects list and bottom Agents panel**:
  - Shared `navAgentDisplayMsg` and `navAgentTitle` across open sessions, background daemon agents, and status-reporting background panes so the top Projects list displays the exact same headline title as the bottom Agents panel instead of falling back to generic tab labels.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
