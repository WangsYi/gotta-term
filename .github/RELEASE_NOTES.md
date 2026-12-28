## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **模型选择器筛选与按真实服务商分组**：
  - 「设置 → 代理与机器」所有模型选择框升级为带搜索框、服务商筛选胶囊与分组列表的弹窗，聚合服务商（如 CommandCode）的模型统一归属在该服务商名下，不再拆出未配置的上游前缀。
  - 输入框底部模型选择器同步支持按真实服务商分组与筛选胶囊，并支持按显示名称搜索及悬停查看完整 ID。
- **修复输入框模型选择器同步、串代理与重复模型问题**：
  - 修复 `AgentSessionPane.View()` 每帧用旧会话 `AvailableModels` 覆盖 `w.agentModelCache` 及 `cacheProbedModels` 空实现问题；保存配置或从全局服务商池同步后立即刷新已打开会话的模型与角色列表。
  - 搜索过滤改为严格限定在当前选中的代理内（不再混入其他代理重复的网关模型或因点击搜索结果被静默切到 OpenCode）；仅当搜索词匹配其他代理名称/ID 时在底部提供明确的「切换到…」操作行。
  - 统一规范化 `custom_provider:` / `gotta-gateway/` / 服务商池前缀进行去重与激活态匹配（修复 `kimi-code-plan-cn/k3` 重复及原生 `minimax/MiniMax-M4` 与网关模型分组/匹配串味）。
- **服务商池 `全部添加` 与实时 `/models` 兼容性增强**：
  - `全部添加` 改为合并实时 `/models` 与离线 `models.dev` 目录（不再只添加离线目录里的 91 个）；离线目录全部添加且未搜索时自动折叠，按钮切换为置灰 `目录已全加（N）`。
  - 拉取/报错提示加上服务商名称前缀，并在切换服务商、`清空`、`全部添加`、删除服务商时清理残留横幅。
  - `FetchRemoteModels` 兼容解析 `name` 与 `supported_endpoints`；本地网关新增按模型 `Endpoints` 自动选协议，修复仅支持 `/messages` 的模型（如 CommandCode 的 14 个 `claude-*` 模型）在 `openai-completions` 服务商下转发失败的问题。
- **内置目录更新**：同步刷新 `models.dev` 服务商目录（333 家 / 10,872 个模型）与 `agentrules` 识别规则（22 个代理 / 144 条）。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Searchable, provider-grouped model pickers**:
  - Replaced flat model dropdowns in Settings → Agents & Machines with searchable popovers featuring provider filter pills and grouped lists so aggregator models (e.g. CommandCode) stay under their owning configured provider instead of leaking unconfigured upstream prefixes.
  - Added provider grouping and filter pills to the composer model picker with display-name search and full-ID tooltips.
- **Fixed composer model picker live sync, cross-agent hijacking, and duplicates**:
  - Fixed `AgentSessionPane.View()` overwriting `w.agentModelCache` with stale session snapshots every frame and replaced the stub `cacheProbedModels` with live cache + open-pane invalidation after saving or syncing from the global pool.
  - Scoped search filtering to the selected rail agent so typing a query never mixes duplicate gateway models from other agents or silently switches the session (e.g. to OpenCode); explicit "Switch to …" action rows appear at the bottom only when the query matches another agent's name/ID.
  - Normalized `custom_provider:`, `gotta-gateway/`, and pool-provider prefixes during deduplication, ownership lookup, and active-state matching (fixing duplicate `kimi-code-plan-cn/k3` entries and preventing native `minimax/MiniMax-M4` from being grouped under CommandCode).
- **Unified "Add all" and live `/models` endpoint compatibility**:
  - Updated `Add all` to merge live `/models` with the offline `models.dev` catalog instead of adding only the offline catalog subset; auto-collapses the offline catalog section once all catalog entries are added.
  - Prefixed fetch status/error banners with the provider name and cleared stale banners on provider switch, clear, add-all, and delete.
  - Updated `FetchRemoteModels` to parse `name` and `supported_endpoints`, and added per-model endpoint routing in the local gateway so `/messages`-only models (such as CommandCode's 14 `claude-*` models) translate cleanly even on an `openai-completions` provider.
- **Catalog refresh**: Bundled updated `models.dev` catalog (333 providers / 10,872 models) and `agentrules` (22 agents / 144 rules).

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
