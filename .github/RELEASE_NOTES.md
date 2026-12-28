## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **移除助手回复上方重复的标题行**：
  - `EntryAssistant` 不再在每段输出顶部重复渲染代理图标与完整会话标题，仅保留右上角紧凑的 `20px` 操作栏（收藏为 Artifact / 分叉 / 引用 / 复制），平时透明隐藏、悬停淡入显示，对话阅读更清爽。
- **修复长输出中 Markdown 表格与代码围栏引发的解析错乱**：
  - 实现符合 CommonMark 的 `parseFenceOpen` / `isFenceClose`：严格匹配同字符（`` ` `` 或 `~`）、闭合长度 `≥` 开启长度且尾部仅允许空白；info string 含反引号的行（如行首 ```` ```inline``` ````）不再误判为开启围栏，彻底避免 4 反引号嵌套 3 反引号或 `~~~` 围栏提前闭合导致后续章节、表格、代码块全部反相吞并。
  - 修复 `parseTableRow` / `isTableSepLine` / `hasTablePipe`：支持转义管道符 `\|` 与行内代码跨度 `` `a | b` ``，保留首尾空列，兼容无外边框 `|` 的标准 GFM 表格，要求表头与分隔行列数一致并在空行 / 围栏 / 标题处立即终止表格。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Removed repeated session title header above every assistant reply**:
  - `EntryAssistant` no longer repeats the agent icon and full session title above each output block; only the compact `20px` right-aligned action strip (Bookmark / Fork / Quote / Copy) remains, fading in on hover.
- **Fixed Markdown table and fenced code block parsing corrupting long outputs**:
  - Implemented CommonMark-compliant `parseFenceOpen` / `isFenceClose` matching fence character (`` ` `` or `~`), length `>=` opener length, and trailing-whitespace-only closing lines, preventing nested 3-backtick blocks, tilde fences, or inline ```` ```code``` ```` lines from prematurely closing or inverting subsequent headings, tables, and code blocks.
  - Updated `parseTableRow` / `isTableSepLine` / `hasTablePipe` to respect `\|` escapes and inline code spans (`` `a | b` ``), preserve empty edge cells, support outer-pipe-less GFM tables, enforce column-count match with the separator row, and terminate cleanly at blank lines, fences, or headings.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
