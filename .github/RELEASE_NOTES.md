## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **新增轻量内置浏览器与 HTML 实时预览（平时零额外占用）**：
  - 基于 MyGo 原生 `ui.WebView`（Windows WebView2 / macOS WKWebView / Linux WebKitGTK），无需打包 Chromium，保持 `CGO_ENABLED=0`。
  - 新增 `browser:open` 与 `browser:split-right` 浏览器标签/右侧分屏，停留在空白起始页时不启动浏览器内核，关闭标签或点击「卸载页面」立即 `Destroy()` 释放内存。
  - 默认启用 `Untrusted: true` 隔离，限制仅允许 `http` / `https` / `file` / `about:blank`，提供精简图标工具栏（后退、前进、刷新/停止、HTTPS 锁图标、单边框地址栏及溢出菜单）与 `localhost` 快捷入口。
  - 编辑器支持 `.html` / `.htm` / `.xhtml` 实时预览（默认源码模式零占用，底栏复用「预览 / 源码」切换，编辑时自动刷新，关闭或切回源码即销毁 WebView）。
- **新增缓存安全、按需注入的 `gotta-browser` MCP 桥接与接管协同**：
  - 新增 `agent.expose_browser_mcp`（**默认关闭**）与 MCP 服务页顶栏 **`浏览器已关` / `浏览器 MCP`** 开关，仅在新建本地会话时注入，绝不中途修改工具列表以保护 LLM 提示词前缀缓存；全部工具 schema 静态且固定字典序输出。
  - 提供 7 个紧凑高效工具（`browser_open` / `browser_snapshot` / `browser_act` / `browser_batch` / `browser_eval` / `browser_screenshot` / `browser_request_takeover`）：支持编号 `ref` DOM 快照、操作同轮回传新快照、Skydive 式多步批处理与页内轮询等待，显著减少轮次与 token 消耗。
  - 绑定 Agent 时顶栏显示 **`接管` / `交回 Agent`** 切换（默认 Agent 全权操作）；用户接管后立即拦截 Agent 操作并返回 `user_took_over`，交回后携带当前页面与登录态继续执行。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Added lightweight built-in browser & live HTML preview (zero idle overhead)**:
  - Uses MyGo's native `ui.WebView` (WebView2 / WKWebView / WebKitGTK) with no bundled Chromium and full `CGO_ENABLED=0` compatibility.
  - Added `browser:open` and `browser:split-right` tab/split panes: the blank start page spawns no WebView process, and closing the tab or clicking Unload calls `Destroy()` immediately.
  - Enforces `Untrusted: true` isolation and safe URL schemes (`http`, `https`, `file`, `about:blank`) with a compact icon-first toolbar and `localhost` quick chips.
  - Added live preview for `.html` / `.htm` / `.xhtml` files in the editor (opens in Source mode by default with zero overhead; toggling Preview lazily creates an untrusted WebView and destroys it on toggle-off or close).
- **Added cache-safe, opt-in `gotta-browser` MCP bridge with collaborative Take Over / Hand Back**:
  - Added `agent.expose_browser_mcp` (default **off**) and a `Browser off` / `Browser MCP` toggle in the MCP Hub header. Injected only at new local session start with static, deterministically sorted schemas so LLM prompt prefix caches remain warm.
  - Exposes 7 compact tools (`browser_open`, `browser_snapshot`, `browser_act`, `browser_batch`, `browser_eval`, `browser_screenshot`, `browser_request_takeover`) featuring short-ref DOM snapshots, snapshot-on-action responses, Skydive-style multi-step batching, and in-page polling waits.
  - Displays a live `Take over` / `Hand back` control in the browser toolbar (full agent control by default; clicking Take over immediately blocks agent actions with `user_took_over` until handed back with preserved page state and cookies).

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
