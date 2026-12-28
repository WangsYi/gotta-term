## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复点击会话导致项目跳顶排序问题**：
  - 切换或点击已有会话（`Activate`）不再更新项目时间戳 `projectUpdatedAt`，侧边栏项目与项目内会话顺序保持稳定固定；新建项目与新建会话的排序行为不变。
- **重整顶栏右上角分屏与检视按钮，杜绝与窗口控制按钮重叠**：
  - 精确重写顶栏标签条宽度计算（完整扣除左右内边距、固定兄弟间距、侧边栏展开/`+` 按钮及滚动箭头宽度，取消空间不足时强制撑宽标签的钳制），确保 `<`、`>`、`+` 始终完整显示。
  - 新增独立的 Lucide 分屏图标（`Columns2` 向右分屏 / `Rows2` 向下分屏），与右侧检视面板图标（`PanelRight`）清晰区分；按钮统一为 `26×26`，分组间增加竖向分割线，并把系统标题栏占位放回顶栏直接子节点，保证按钮右边缘严格位于窗口控制按钮左侧。
  - 顶栏宽度较窄（`< 760`，含更新角标时 `< 850`）时，自动将两个分屏按钮折叠为单个下拉按钮（菜单含向右/向下/向左/向上四个分屏方向）。
  - 收紧更新角标边距，避免额外偏移。
- **默认启动窗口改为最大化**：
  - 正常启动与新建窗口默认以最大化（`Maximized: true`）铺满屏幕，保留系统任务栏与窗口控制按钮，还原尺寸仍为 `1280×780`；从标签栏拖拽拆出的新窗口继续按落点大小打开。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed project reordering when clicking a session**:
  - Activating an existing session (`Activate`) no longer bumps `projectUpdatedAt`, keeping sidebar project and session order fixed. Creating new projects or sessions still records timestamps as before.
- **Redesigned top-bar split & inspector controls to prevent overlap with window caption buttons**:
  - Fixed tab-strip width math to account for horizontal padding, flex gaps across all siblings, sidebar/`+` buttons, and scroll arrows without forcing tab widths wider than available space.
  - Added distinct `Columns2` (Split Right) and `Rows2` (Split Down) icons separated from the `PanelRight` inspector toggle by a subtle vertical divider (`26×26` compact controls). Moved the OS caption spacer directly under the top bar and tightened update badge margins so controls always stay cleanly left of minimize/maximize/close.
  - On narrow bars (`< 760` DIP, or `< 850` with an update badge), Split Right and Split Down automatically collapse into a single Split dropdown menu offering all four directions (Right / Down / Left / Up).
- **Default window now opens maximized**:
  - Normal launches and new windows start maximized (`Maximized: true`), keeping the taskbar and window controls while restoring to `1280×780`. Tear-off windows dragged from the tab strip keep their dropped window size.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
