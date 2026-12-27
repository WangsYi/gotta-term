## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复小米蓝牙语音遥控器（RC003）无法识别与乱识别**：
  - 修复 Windows BLE GATT 订阅描述符结构体（`BTH_LE_GATT_DESCRIPTOR_VALUE`）缺失 union 填充导致 CCCD 订阅异常的问题（补齐为标准 80 字节、`DataSize` 偏移 72）。
  - 修复 ATVV v1.0 `CAPS_RESP` 字节错读把 16kHz 音频误降为 8kHz、以及未读取 `AUDIO_START` 真实 codec 导致识别结果变成乱码的问题；同时修复收到远端 `AUDIO_STOP` 后回发 `MIC_CLOSE` 引发的回环。
  - 按协议帧长精确区分 ATVV v1.0 无头 120B 音频流与 v0.4 134B 分帧，移除误裁前导零字节逻辑，并加入温和的弱音自动增益（`NormalizeQuietPCM`）提升手持遥控器识别准确率。
  - 应用启动时自动探测并连接已配对的 RC003（含 6 秒休眠唤醒自动重连），支持焦点在编辑器分屏时自动投递到同标签页 Agent 输入框、纯终端标签页下直接粘贴到当前终端、无有效语音时给出明确提示，并打通预览态下按遥控器 OK/确认键直接发送。
- **修复远程 SSH 会话点击文件/目录链接报 `ssh: not connected`**：
  - 修复远端 daemon 重启检查误调用 `pool().Acquire` 向连接池写入未建连僵尸客户端的问题，改为只读 `GetByHost`；`sshconn.Client.Connecting()` 仅在已发起 `Dial` 时返回真，`getClient()` 在握手进行中自动等待建连完成。
  - 修复 `pruneSSHClients()` 未计入远程 `AgentSessionPane` 与远端 daemon 主机导致共享 SSH 连接被提前清理的问题。
  - 远程聊天点击路径链接改为在后台确保 SSHFS 已连接并正确展开 `~/` 后先 `Stat`（断开时自动重连重试一次）：目录自动在右侧文件树打开定位，不存在路径仅在底部温和提示而不再生成空白报错标签页，文件则正常加载进编辑器。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed Xiaomi Bluetooth Voice Remote 2 Pro (RC003) voice capture & recognition**:
  - Fixed Windows `BTH_LE_GATT_DESCRIPTOR_VALUE` layout (padded to the exact 80-byte SDK struct with `DataSize` at offset 72) so GATT CCCD notifications subscribe reliably.
  - Fixed ATVV v1.0 `CAPS_RESP` codec byte parsing (preventing 16 kHz audio from being misclassified as 8 kHz), adopted the authoritative codec byte from `AUDIO_START`, and stopped echoing `MIC_CLOSE` on remote-initiated `AUDIO_STOP`.
  - Properly differentiated headerless ATVV v1.0 120-byte ADPCM streams from framed ATVV v0.4 134-byte streams, removed the bogus `00 00 00` prefix stripping, and added gentle quiet-speech gain normalization (`NormalizeQuietPCM`).
  - Added automatic RC003 discovery & connection on app startup (with 6s wake/reconnect retry), sibling Agent pane / terminal fallback delivery, explicit empty-speech feedback, and Enter/OK confirm-key submission while previewing.
- **Fixed `ssh: not connected` when clicking file/directory links in remote SSH sessions**:
  - Stopped `daemon_state` cleanup from planting undialed zombie `*sshconn.Client` entries via `Acquire`, hardened `Client.Connecting()` and made `getClient()` wait for in-flight handshakes.
  - Preserved pooled SSH clients referenced by active remote `AgentSessionPane` tabs and connected remote daemons in `pruneSSHClients()`.
  - Updated remote chat link handling to ensure a live SSHFS off-thread, expand `~/` paths, retry once on stale links, open directories in the Files drawer, surface missing paths via a clean status notice, and open files cleanly in the editor.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
