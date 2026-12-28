## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复「设置 → 代理与机器」中模型配置卡片未显示的问题**：
  - 此前「登录与模型配置」卡片仅挂载在独立 `AgentsPane.View()` 中，未挂载在设置页嵌入视图 `renderEmbedded()` 里。现已补挂并置顶于机器摘要卡正下方，打开 **设置 → 代理与机器** 即可直接管理登录态、默认模型、方案、服务商与模型列表，无需滚动翻找。
- **修复代理列表排序**：
  - 代理列表改为 **已安装置顶 → 未安装在后 → 组内按代理名称字母升序排列**，默认选中逻辑同步使用该顺序。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed missing Auth & Model Config card in Settings → Agents & Machines**:
  - Mounted `envModelConfigCard` inside the embedded Settings view (`renderEmbedded`) directly below the machine summary card so Auth badges, Login, Default Model, Profiles, Providers, and Model editors are immediately visible without scrolling.
- **Fixed agent list ordering**:
  - Sorted detected agents with **installed agents pinned first**, then **alphabetically by name** within both installed and uninstalled groups (and aligned default agent selection with the same order).

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
