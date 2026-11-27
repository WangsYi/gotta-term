# 架构说明

**简体中文** · [English](architecture.en.md)

Gotta（`gotta-term`）是一个基于 MyGo 构建的桌面应用：`main.go` 负责创建窗口，
`internal/workspace` 负责界面绘制与工作区调度，其下的各模块均为纯 Go 实现。

## 核心模型

```
window → spaces → tabs → panes
```

- **Space（空间）** — 单台机器上的工作空间，键格式为 `<machine>/<space id>`；本机的机器名为空（`/main`）。
- **Tab（标签页）** — 空间内的一项工作视图，持有一棵窗格树；叶子节点可以是 Shell、编辑器窗格、SSH 会话或某台机器上托管终端的数据流。
- **Pane（窗格）** — 标签页树中的叶子节点；分屏采用带权重的行、列二叉树布局。

两类 Space 拥有不同的标签页模型：

- **普通空间（Ordinary spaces）** — 本机、WSL 发行版或 SSH 主机。每台机器默认带有一个隐式主空间（`main`），用户也可以新建更多空间；其中的标签页为普通 Shell、WSL 会话或 `ssh` 进程。
- **herdr 空间（herdr spaces）** — 对应某个 `herdr` 节点的工作空间，数据读取自其 core 的 `herdr-app` 文档；标签页流式接管远端终端，空间内包含哪些标签与排布以该文档为唯一真实来源。

## 数据源（Sources）

流式接管其他机器终端的窗格都会记录其 `Source`。`localSource` 管理本窗口的本地 Shell；`herdrSource` 封装一个 `herdr` core（`internal/hc`）并实现 `Source` 接口：分组（spaces）、条目（tabs）、打开（`PaneSpec`）、状态与文档写回。

`herdr` 的文档是其所属空间的唯一真实来源，因此本窗口也会将编辑写回文档（新建/关闭标签、跨空间移动窗格、重命名或关闭空间）。所有写操作经由互斥锁（`wmu`）串行化并携带读取时的文档版本号（`lver`），避免并发写入静默覆盖彼此。经由本地 core 访问远端终端时，其地址在本地呈现为 `machine/term`，而远端侧表示为裸 `term`；因此布局在读取时补全限定名，在写回时去掉前缀本地化。

## 会话与窗格（Sessions & Panes）

- `internal/session` 负责 ConPTY 生命周期与命令块（Block）模型。Shell 集成脚本使用每次会话随机生成的 nonce 标记命令边界，以区分集成标记与用户输入。`session.NewBare` 透传控制台自身的行编辑能力以保证交互式程序正常运行；`session.NewRaw` 则将程序（如 `ssh`、`hc attach`）直接作为会话进程运行。
- `internal/termview` 负责渲染会话：命令块视图、命令输入编辑器、菜单与窗格控制条。每次提交命令或渲染前，输入光标都会归位至编辑器的逻辑行首。
- `internal/pty` 封装 ConPTY 并内嵌附带来自 Windows Terminal 的 `conpty.dll` 与 `OpenConsole.exe`。

## 线程模型（Threading）

窗格、会话、标签页、空间及分屏树只允许在 UI 线程上变更。后台任务（拨号连接、刷新、文件系统监听、文档写回）通过带缓冲通道或 `Workspace.post` 把结果投递回 `View` 顶部统一消费。工作线程唯一可以直接调用的方法是 `Invalidate`；切勿在 UI 线程之外读取编辑器内部状态（应使用线程安全的快照方法 `Buffer.String()`）。

## 文件系统与 Git（Filesystems & Git）

`internal/vfs` 在统一接口之后提供了三种实现：`Local`、`Posix`（通过 `//wsl.localhost/<distro>` 访问 WSL，路径清理时必须保留前缀双斜杠）和 `SSHFS`（复用 SSH / 批量通道操作，所有 I/O 均在 UI 线程之外执行）。文件浏览器与编辑器均基于此接口工作；远程目录树会跳过文件监听和轮询 mtime。

`internal/gitcmd` 支持本地进程或经 SSH 通道执行 `git`，并识别 `git` 返回语义，使非 Git 仓库目录呈现友好提示而非原始的 `exit status 128`。

## 状态持久化（Persistence）

配置目录中的 `workspace.json` 保存了窗口、标签页、窗格树、空间以及各窗格关联的数据源（`Source`）。启动恢复时会先向数据源发起连接并暂挂对应标签页直到机器应答；连接建立后，`herdr` 机器的空间内容即从其文档中载入。

`settings.toml` 存放应用设置（TOML 格式配置），自定义主题以 YAML 文件形式存放在 `themes/` 目录下。

## 模块职责分布

| 包 / 目录 | 职责说明 |
| --- | --- |
| `internal/workspace` | 窗口主视图：标签页、分屏、空间、导航栏、命令面板、设置页、文件浏览器、Git 面板、拖拽与会话恢复。 |
| `internal/session` | PTY 会话、命令块模型、Prompt 标记、Shell 集成。 |
| `internal/termview` | 终端窗格渲染与输入交互。 |
| `internal/pty` | ConPTY 封装与内嵌控制台组件。 |
| `internal/hc` | `herdr` core 客户端：连接、终端、文档与事件流。 |
| `internal/herdr` | 旧版 `herdr` CLI 桥接（经由 SSH 的控制/观测流）。 |
| `internal/agentrules` | 内置编码 Agent 检测规则及导航栏屏幕状态匹配器。 |
| `internal/sshconn` | 原生 SSH 连接池与多路复用通道管理。 |
| `internal/filetree` | 支持 `.gitignore` 匹配与文件监听的懒加载文件树。 |
| `internal/editorpane` | 代码编辑器窗格及分页日志查看器。 |
| `internal/vfs` | 本地、WSL 与 SSHFS 虚拟文件系统抽象。 |
| `internal/gitcmd` | 本地与 SSH 远程 Git 客户端。 |
| `internal/theme` | 内置主题、自定义 YAML 主题及派生 UI 配色。 |
| `internal/icons` | 可替换图标集（Lucide + Simple Icons + 自定义 Agent SVG）。 |
| `internal/fonts` | 内嵌 Hack 与 GottaSymbols 字体。 |
| `internal/i18n` | 界面国际化翻译（英文与简体中文）。 |
| `internal/settings` | 强类型配置存储及其文件变更监听。 |
| `internal/keymap` | 快捷键映射表与用户自定义覆盖。 |
| `internal/history`, `internal/complete` | 命令历史与路径/命令自动补全。 |
| `internal/shell`, `internal/sshconfig` | Shell 集成脚本与 `~/.ssh/config` 解析器。 |
