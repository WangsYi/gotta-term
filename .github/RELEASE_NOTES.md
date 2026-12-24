## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **长对话时间线虚拟化与分组缓存**：条目超过 `24` 条时基于实测高度占位符跳过离屏绘制（预留 `600px` overscan，末尾 4 条与未测量条目保持直绘，`workCycle` 按展开/折叠分别记高，字号/宽度变化自动重测）；`timelineItemsFor` 按 `(entryCount, lastID, lastLen, state)` 缓存 `groupTimelineItems`；新增 `nextKey` 统一去重，避免重复 entry ID 导致同帧重复绑定 `ui.Handle` 或产生重复 key panic。
- **弹窗背景模糊降本与开关**：新增 `appearance.window.modal_blur`（默认 `false`，位于 **设置 → 外观 → 弹窗背景模糊**）；关闭时以略加深半透明遮罩替代全屏高斯模糊以降低 GPU 开销，开启时统一为较轻的 `Radius: 2.0`。
- **新建面板与 CI 修复**：`quickLaunchActiveDir` 在调用方直接修改 `ql.cwd` 时优先使用新 `ql.cwd`（修复 `TestKettuNewSessionInPlaceMorphAndProjectRegistration`）；结构化代理行补充版本号 tooltip，并更新 `TestRedesignedLaunchModalShowsMachineAgentDirectory` 断言 `"Stream JSON"`。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Long-chat timeline virtualization & grouping cache**: Virtualizes offscreen items when a conversation exceeds `24` items using measured-height placeholders (`600px` overscan; last 4 items and unmeasured items stay live; `workCycle` heights are tracked separately for open/closed states and reset on font/width changes). `timelineItemsFor` caches `groupTimelineItems` by `(entryCount, lastID, lastLen, state)`. Added `nextKey` deduplication so duplicate entry IDs never bind one `ui.Handle` twice or trigger duplicate-key panics.
- **Modal backdrop blur toggle**: Added `appearance.window.modal_blur` (default `false`, in **Settings → Appearance → Modal backdrop blur**). When off, modals use a slightly deeper scrim with zero full-screen blur cost; when on, all 4 modal overlays share a lighter `Radius: 2.0` blur.
- **Quick Launch & CI fixes**: `quickLaunchActiveDir` now respects direct `ql.cwd` updates (fixes `TestKettuNewSessionInPlaceMorphAndProjectRegistration`); structured agent rows show their version in a tooltip and `TestRedesignedLaunchModalShowsMachineAgentDirectory` now asserts `"Stream JSON"`.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
