const I18N = {
  zh: {
    "page.title": "Gotta (gotta-term) — 原生 Windows 命令块与 Coding Agent 终端",
    "nav.features": "特性",
    "nav.preview": "交互预览",
    "nav.download": "下载",
    "nav.shortcuts": "快捷键",
    "hero.pill_meta": "Windows 10/11 ConPTY · 原生 Go · MIT",
    "hero.title": "专为命令行块与 Coding Agent 打造的原生 Windows 终端",
    "hero.subtitle":
      "基于 MyGo 原生 UI 与 Windows Terminal ConPTY 打造，零 Electron 依赖。将结构化命令块、全屏 Agent TUI、多机工作空间、文件浏览器与 Git 面板融于单个原生可执行文件。",
    "hero.cta_primary": "下载完整安装包 (含 hc)",
    "hero.cta_secondary": "仅下载基础安装包",
    "hero.cta_preview": "查看交互演示",
    "hero.footnote": "提供 x64 NSIS 安装包（默认不勾选桌面快捷方式）与便携版 gotta.exe",
    "preview.mode_agent": "Agent 分屏与状态监控",
    "preview.mode_blocks": "命令块与嵌入式输入",
    "preview.divider_width": "分割线宽度",
    "preview.nav_search": "搜索工作区或 Agent...",
    "preview.agents_title": "▾ Agents",
    "preview.git_changes": "变更 (3)",
    "preview.git_commits": "最近提交",
    "preview.input_hint": "输入命令、粘贴图片为路径，或按 Alt+1 / Alt+2 联动文件与 Git 面板…",
    "preview.caption":
      "提示：将鼠标移到窗格顶部中央可预览悬停控制条（避免遮挡 Agent TUI 底部按钮）；可点击左侧 Rail、Agent 列表或上方滑块实时切换展示效果。",
    "features.title": "核心架构与实用设计",
    "features.subtitle": "克制且贴近日常高强度终端与编码 Agent 协同场景的工程实现",
    "f1.title": "纯正原生性能，零 WebView",
    "f1.desc":
      "直接编译为原生 Windows 可执行文件，使用 MyGo 原生绘制引擎、Windows Terminal ConPTY（conpty.dll / OpenConsole.exe）与 libghostty-vt，冷启动快、内存占用低。",
    "f2.title": "命令块与完整 TUI 兼容",
    "f2.desc":
      "基于会话随机 nonce 标记 PowerShell / bash / zsh 命令边界，支持过滤、书签与搜索；同时在 Bare / Raw 与备用屏下完整透传光标、鼠标与按键恢复，退出异常不串码。",
    "f3.title": "专为编码 Agent 优化的侧边栏",
    "f3.desc":
      "内置 22 种 Agent 检测规则并支持 OSC 7501 状态协议，以「单色 Agent 图标 + 状态着色标题」单行紧凑展示运行中、待确认与完成状态，点击直达对应分屏。",
    "f4.title": "无遮挡悬浮控制与自定义分屏",
    "f4.desc":
      "支持任意二叉树分屏、跨标签拖拽与编辑器独立窗口弹出。窗格控制仅在指针移入窗格顶部中央时轻量显现并向两侧展开，不遮挡 Codex / Claude 等 TUI 操作按钮；支持自定义分割线宽度与颜色。",
    "f5.title": "跨机空间与共享连接",
    "f5.desc":
      "统一管理本机、WSL（保留 //wsl.localhost 语义）、原生 SSH 复用通道与可选 herdr-core（hc），并让文件树与 Git 面板随当前焦点终端目录自动联动。",
    "f6.title": "图片路径落地粘贴与主题定制",
    "f6.desc":
      "剪贴板图片或文件会自动写入本地 %TEMP%\\gotta 或 WSL / SSH 远端 /tmp 并转换为 Shell 引号路径粘贴；内置纯色/渐变及兼容 Warp YAML 的自定义主题与快捷键设置。",
    "dl.title": "获取 Gotta",
    "dl.subtitle": "支持 Windows 10 / 11 (x64)，内置 ConPTY 运行时，开箱即用",
    "dl.rec_badge": "推荐安装",
    "dl.std_badge": "精简安装包",
    "dl.port_badge": "免安装",
    "dl.with_hc_desc":
      "完整 NSIS 安装包，附带 Windows hc.exe 与 Linux x86_64/arm64 herdr-core，适合初次安装或升级（安装完成页默认不勾选创建桌面快捷方式）。",
    "dl.standalone_desc":
      "不含 hc 的标准安装包；若原安装目录已存在 hc.exe，升级时会自动重命名保留原有核心而不会被删除。",
    "dl.portable_desc":
      "独立便携可执行文件，可直接放置于任意目录运行，并可通过 GitHub Release 中的 SHA256SUMS.txt 校验完整性。",
    "dl.btn_download": "立即下载",
    "dl.all_releases": "查看全部 GitHub Releases ↗",
    "dl.checksums": "校验和 SHA256SUMS.txt ↗",
    "dl.build_title": "从源码直接构建（Go 1.27.3+，直连上游 MyGo，无需本地补丁）",
    "dl.copy_cmd": "复制命令",
    "dl.copied_cmd": "已复制",
    "keys.title": "常用默认快捷键",
    "keys.subtitle": "所有快捷键均可直接在设置面板（Ctrl+,）或 settings.toml 中重新映射",
    "k.new_tab": "新建标签页",
    "k.switch_tab": "切换第 1–9 个标签页",
    "k.split": "向右 / 向下分屏",
    "k.focus": "按方向切换焦点窗格",
    "k.close": "关闭当前窗格",
    "k.palette": "打开命令面板",
    "k.settings": "打开设置界面",
    "k.panels": "切换文件浏览器 / Git 面板",
    "k.files": "快速打开文件",
    "k.window": "新建独立窗口",
    "footer.note":
      "以 MIT 协议开源发布，由作者个人独立维护（不接受外部 Pull Request，欢迎阅读源码、使用及依 MIT 协议自行 Fork）。",
    "footer.arch": "架构说明",
    "footer.contrib": "贡献政策",
  },
  en: {
    "page.title": "Gotta (gotta-term) — Native Windows Command-Block & Agent Terminal",
    "nav.features": "Features",
    "nav.preview": "Preview",
    "nav.download": "Download",
    "nav.shortcuts": "Shortcuts",
    "hero.pill_meta": "Windows 10/11 ConPTY · Native Go · MIT",
    "hero.title": "A Native Windows Terminal Built for Command Blocks & Coding Agents",
    "hero.subtitle":
      "Written in Go on top of MyGo's native UI and Windows Terminal ConPTY — zero Electron overhead. Combines structured command blocks, full-screen TUI fidelity, multi-machine spaces, explorer, editor, and Git panels in one binary.",
    "hero.cta_primary": "Download Installer (with hc)",
    "hero.cta_secondary": "Standalone Installer",
    "hero.cta_preview": "Interactive Preview",
    "hero.footnote": "Windows x64 NSIS installers (desktop shortcut unchecked by default) & portable gotta.exe",
    "preview.mode_agent": "Agent Splits & Live Status",
    "preview.mode_blocks": "Command Blocks & Input",
    "preview.divider_width": "Divider width",
    "preview.nav_search": "Search spaces and agents...",
    "preview.agents_title": "▾ Agents",
    "preview.git_changes": "Changes (3)",
    "preview.git_commits": "Recent commits",
    "preview.input_hint": "Type a command, paste images as quoted paths, or press Alt+1 / Alt+2…",
    "preview.caption":
      "Tip: Hover top-center inside a pane to expand its non-intrusive controls; click the left rail, agent rows, or divider controls above.",
    "features.title": "Engineering & Architecture",
    "features.subtitle": "Focused, native Windows workflows tailored for daily engineering and CLI coding agents",
    "f1.title": "Pure Native Performance",
    "f1.desc":
      "Compiles straight to a native Windows binary over MyGo, bundled Windows Terminal ConPTY (conpty.dll & OpenConsole.exe), and libghostty-vt without Chromium or WebView2.",
    "f2.title": "Command Blocks + Full-Screen TUIs",
    "f2.desc":
      "Per-session nonce markers capture PowerShell, bash, and zsh block boundaries with filtering and search, while bare/raw and alt-screen sessions pass straight through with clean mode resets.",
    "f3.title": "Agent-Aware Navigator",
    "f3.desc":
      "Detects 22 coding agents using bundled rules and OSC 7501 records, displaying each agent as a crisp single-line monochrome icon plus state-tinted title that jumps straight to its pane.",
    "f4.title": "Hover-Only Chrome & Custom Dividers",
    "f4.desc":
      "Arbitrary binary split trees, cross-tab pane drag-and-drop, and popped-out editor windows. Top-center controls stay hidden until pane hover and expand cleanly above TUI buttons, with configurable divider width & color.",
    "f5.title": "Local, WSL, SSH & herdr Spaces",
    "f5.desc":
      "Unifies local shells, WSL (preserving //wsl.localhost paths), multiplexed SSH/SSHFS, and optional herdr-core (hc), keeping Explorer (Alt+1) and Git (Alt+2) synced to your focused pane.",
    "f6.title": "Smart Clipboard & YAML Themes",
    "f6.desc":
      "Clipboard files and images materialize in %TEMP%\\gotta or remote /tmp as shell-quoted paths. Supports solid/gradient themes, Warp YAML themes, and custom keybindings.",
    "dl.title": "Download Gotta",
    "dl.subtitle": "Ready for Windows 10 / 11 (x64) with bundled ConPTY binaries",
    "dl.rec_badge": "Recommended",
    "dl.std_badge": "Minimal Setup",
    "dl.port_badge": "Portable",
    "dl.with_hc_desc":
      "Complete NSIS installer bundling Windows hc.exe plus Linux x86_64/arm64 herdr-core binaries. Desktop shortcut stays unchecked by default.",
    "dl.standalone_desc":
      "Installer without hc. Safe for upgrading existing installations: any pre-existing hc.exe in the target directory is preserved cleanly.",
    "dl.portable_desc":
      "Standalone executable ready to run from any folder. Verify file integrity anytime against SHA256SUMS.txt attached to each GitHub Release.",
    "dl.btn_download": "Download",
    "dl.all_releases": "Browse all GitHub Releases ↗",
    "dl.checksums": "SHA256SUMS.txt ↗",
    "dl.build_title": "Build from source (Go 1.27.3+, builds directly against upstream MyGo)",
    "dl.copy_cmd": "Copy commands",
    "dl.copied_cmd": "Copied",
    "keys.title": "Default Shortcuts",
    "keys.subtitle": "Every keybinding can be customized in Settings (Ctrl+,) or settings.toml",
    "k.new_tab": "New tab",
    "k.switch_tab": "Switch to tab 1–9",
    "k.split": "Split pane right / down",
    "k.focus": "Move pane focus",
    "k.close": "Close current pane",
    "k.palette": "Command palette",
    "k.settings": "Open Settings",
    "k.panels": "Toggle Explorer / Git panel",
    "k.files": "Quick open file palette",
    "k.window": "New window",
    "footer.note":
      "Open-source under the MIT License and personally maintained (external PRs are not accepted; reading, personal builds, and forks are welcome).",
    "footer.arch": "Architecture",
    "footer.contrib": "Contributing",
  },
};

function detectLang() {
  try {
    const q = new URLSearchParams(window.location.search).get("lang");
    if (q === "zh" || q === "en") return q;
  } catch (_) {}
  try {
    const saved = localStorage.getItem("gotta-site-lang");
    if (saved === "zh" || saved === "en") return saved;
  } catch (_) {}
  return "zh";
}

let currentLang = detectLang();
let currentRepoUrl = "";

function syncDocLinks() {
  if (!currentRepoUrl) return;
  const readmeEl = document.getElementById("link-readme");
  const archEl = document.getElementById("link-arch");
  if (readmeEl) {
    readmeEl.href = currentLang === "en" ? `${currentRepoUrl}/blob/HEAD/README.en.md` : `${currentRepoUrl}#readme`;
  }
  if (archEl) {
    archEl.href = currentLang === "en" ? `${currentRepoUrl}/blob/HEAD/docs/architecture.en.md` : `${currentRepoUrl}/blob/HEAD/docs/architecture.md`;
  }
}

function applyLang(lang) {
  currentLang = lang === "en" ? "en" : "zh";
  document.documentElement.lang = currentLang === "zh" ? "zh-CN" : "en";
  try {
    localStorage.setItem("gotta-site-lang", currentLang);
  } catch (_) {}

  const dict = I18N[currentLang];
  if (dict["page.title"]) {
    document.title = dict["page.title"];
  }
  document.querySelectorAll("[data-i18n]").forEach((el) => {
    const key = el.getAttribute("data-i18n");
    if (dict[key]) {
      el.textContent = dict[key];
    }
  });
  const toggle = document.getElementById("lang-toggle");
  if (toggle) {
    toggle.textContent = currentLang === "zh" ? "EN" : "中文";
  }
  syncDocLinks();
}

function inferRepoSlug() {
  const host = window.location.hostname || "";
  if (host.endsWith(".github.io")) {
    const owner = host.slice(0, -".github.io".length);
    const seg = window.location.pathname.split("/").filter(Boolean)[0];
    if (owner && seg) {
      return `${owner}/${seg}`;
    }
  }
  return "";
}

function wireRepoLinks(meta) {
  const repo = (meta && meta.repo) || inferRepoSlug();
  const ver = (meta && meta.version) || "0.1.5";
  const repoUrl = (meta && meta.repoUrl) || (repo ? `https://github.com/${repo}` : "");
  const dlBase = repoUrl ? `${repoUrl}/releases/latest/download` : "";

  const versionTag = document.getElementById("hero-version-tag");
  if (versionTag) versionTag.textContent = `v${ver}`;

  const fWithHc = `gotta-setup-${ver}-amd64-with-hc.exe`;
  const fStd = `gotta-setup-${ver}-amd64.exe`;
  const fPort = "gotta.exe";

  document.getElementById("file-with-hc").textContent = fWithHc;
  document.getElementById("file-standalone").textContent = fStd;
  document.getElementById("file-portable").textContent = fPort;

  const setHref = (id, url) => {
    const el = document.getElementById(id);
    if (el && url) el.href = url;
  };

  if (repoUrl) {
    currentRepoUrl = repoUrl;
    setHref("nav-github", repoUrl);
    setHref("cta-with-hc", `${dlBase}/${fWithHc}`);
    setHref("cta-standalone", `${dlBase}/${fStd}`);
    setHref("dl-with-hc", `${dlBase}/${fWithHc}`);
    setHref("dl-standalone", `${dlBase}/${fStd}`);
    setHref("dl-portable", `${dlBase}/${fPort}`);
    setHref("dl-all-releases", `${repoUrl}/releases`);
    setHref("dl-checksums", `${dlBase}/SHA256SUMS.txt`);
    setHref("link-contrib", `${repoUrl}/blob/HEAD/CONTRIBUTING.md`);
    setHref("link-license", `${repoUrl}/blob/HEAD/LICENSE`);
    syncDocLinks();
  }

  return { repo, repoUrl };
}

async function hydrateLatestRelease() {
  let meta = null;
  try {
    const res = await fetch("./release-meta.json", { cache: "no-store" });
    if (res.ok) meta = await res.json();
  } catch (_) {}

  const { repo } = wireRepoLinks(meta);
  const apiUrl = (meta && meta.latestReleaseApi) || (repo ? `https://api.github.com/repos/${repo}/releases/latest` : "");
  if (!apiUrl) return;

  try {
    const res = await fetch(apiUrl, { headers: { Accept: "application/vnd.github+json" } });
    if (!res.ok) return;
    const rel = await res.json();
    if (!rel || !rel.tag_name) return;

    const cleanVer = rel.tag_name.replace(/^v/, "");
    const versionTag = document.getElementById("hero-version-tag");
    if (versionTag) versionTag.textContent = rel.tag_name;

    const findAsset = (pred) => (rel.assets || []).find((a) => pred(a.name));
    const aWithHc = findAsset((n) => n.endsWith("-with-hc.exe"));
    const aStd = findAsset((n) => n.includes("-setup-") && n.endsWith(".exe") && !n.endsWith("-with-hc.exe"));
    const aPort = findAsset((n) => n === "gotta.exe");
    const aSums = findAsset((n) => n === "SHA256SUMS.txt");

    if (aWithHc) {
      document.getElementById("file-with-hc").textContent = aWithHc.name;
      document.getElementById("dl-with-hc").href = aWithHc.browser_download_url;
      document.getElementById("cta-with-hc").href = aWithHc.browser_download_url;
    } else {
      document.getElementById("file-with-hc").textContent = `gotta-setup-${cleanVer}-amd64-with-hc.exe`;
    }
    if (aStd) {
      document.getElementById("file-standalone").textContent = aStd.name;
      document.getElementById("dl-standalone").href = aStd.browser_download_url;
      document.getElementById("cta-standalone").href = aStd.browser_download_url;
    }
    if (aPort) {
      document.getElementById("file-portable").textContent = aPort.name;
      document.getElementById("dl-portable").href = aPort.browser_download_url;
    }
    if (aSums) {
      document.getElementById("dl-checksums").href = aSums.browser_download_url;
    }
    if (rel.html_url) {
      document.getElementById("dl-all-releases").href = rel.html_url;
    }
  } catch (_) {}
}

function setupInteractivePreview() {
  const win = document.getElementById("gotta-window");
  const modeBtns = document.querySelectorAll(".mode-pill");
  const stages = document.querySelectorAll("[data-stage]");
  const railBtns = document.querySelectorAll(".rail-btn");
  const sidePanels = document.querySelectorAll("[data-side-panel]");
  const tabs = document.querySelectorAll(".win-tab");

  const setViewMode = (mode) => {
    modeBtns.forEach((b) => b.classList.toggle("is-active", b.dataset.viewMode === mode));
    stages.forEach((s) => s.classList.toggle("is-active", s.dataset.stage === mode));
    tabs.forEach((t) => {
      const want = mode === "blocks" ? "blocks" : "codex";
      t.classList.toggle("is-active", t.dataset.tab === want);
    });
  };

  modeBtns.forEach((btn) => {
    btn.addEventListener("click", () => setViewMode(btn.dataset.viewMode));
  });

  tabs.forEach((tab) => {
    tab.addEventListener("click", () => {
      setViewMode(tab.dataset.tab === "blocks" ? "blocks" : "agent");
    });
  });

  railBtns.forEach((btn) => {
    btn.addEventListener("click", () => {
      const target = btn.dataset.side;
      railBtns.forEach((b) => b.classList.toggle("is-active", b === btn));
      sidePanels.forEach((p) => p.classList.toggle("is-active", p.dataset.sidePanel === target));
    });
  });

  document.querySelectorAll(".agent-row").forEach((row) => {
    row.addEventListener("click", () => {
      setViewMode("agent");
      document.querySelectorAll(".agent-row").forEach((r) => r.classList.toggle("is-selected", r === row));
      const paneKey = row.dataset.focusAgent === "claude" ? "claude" : "codex";
      document.querySelectorAll(".term-pane").forEach((p) => {
        p.classList.toggle("is-focused", p.dataset.pane === paneKey);
      });
    });
  });

  const widthInput = document.getElementById("divider-width-range");
  const widthLabel = document.getElementById("divider-width-val");
  if (widthInput && win && widthLabel) {
    widthInput.addEventListener("input", () => {
      const val = `${widthInput.value}px`;
      win.style.setProperty("--split-width", val);
      widthLabel.textContent = val;
    });
  }

  document.querySelectorAll(".swatch").forEach((sw) => {
    sw.addEventListener("click", () => {
      document.querySelectorAll(".swatch").forEach((s) => s.classList.toggle("is-active", s === sw));
      if (win) win.style.setProperty("--split-color", sw.dataset.color);
    });
  });

  const copyBtn = document.getElementById("copy-build-cmd");
  const cmdCode = document.getElementById("build-cmd-code");
  if (copyBtn && cmdCode) {
    copyBtn.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(cmdCode.textContent);
        copyBtn.textContent = I18N[currentLang]["dl.copied_cmd"];
        setTimeout(() => {
          copyBtn.textContent = I18N[currentLang]["dl.copy_cmd"];
        }, 1600);
      } catch (_) {}
    });
  }
}

document.addEventListener("DOMContentLoaded", () => {
  applyLang(currentLang);
  const langToggle = document.getElementById("lang-toggle");
  if (langToggle) {
    langToggle.addEventListener("click", () => {
      applyLang(currentLang === "zh" ? "en" : "zh");
    });
  }
  setupInteractivePreview();
  hydrateLatestRelease();
});
