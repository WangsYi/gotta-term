## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **Windows 在线自动更新修复与加速**：
  - 修复从旧版（如 `0.2.43`/`0.2.44`）应用内静默更新时因旧 `gotta.exe` 句柄未释放导致 NSIS 跳过主程序覆盖、校验报错 `version after install is ..., expected ...` 的问题。
  - 在 NSIS 安装包钩子（`build/installer.nsh`）与更新辅助脚本（`update.ps1`）双层增加静默模式下的 **rename-aside（重命名让位）与失败自动回滚**，并记录安装目录残留占用进程日志；从已安装的 `0.2.43`/`0.2.44` 在线升级即可直接生效。
  - 安装包重启更新前优雅关闭本地 `gotta.exe --daemon`，避免 NSIS `CloseApp` 等待 10 秒后强杀，显著缩短更新耗时。
- 同时包含 `v0.2.44` 的全部功能与修复（网关额度查询与自动启动、流式视频预览、文件链接定位与资源管理器打开、MiniMax Code 思考强度、MyGo `v0.11.1` 与 2K/RDP 文字平滑等）。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Windows self-update reliability & speed**:
  - Fixed silent in-app updates failing with `version after install is ..., expected ...` when `gotta.exe` was briefly locked during NSIS overwrite.
  - Added rename-aside + automatic rollback on failure in both the NSIS installer hook (`build/installer.nsh`) and the update helper script (`update.ps1`), plus remaining-process diagnostics in `update.log` — works automatically even when upgrading from already-installed `0.2.43`/`0.2.44`.
  - Gracefully shut down the local `gotta.exe --daemon` before installer restarts instead of letting NSIS `CloseApp` stall for 10 seconds and force-kill it.
- Includes all features and fixes from `v0.2.44` (local gateway quota dashboard & auto-start, streaming video preview, file link reveal/locate, MiniMax Code thinking effort, MyGo `v0.11.1` + 2K/RDP text smoothing).

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
