const I18N = {
  zh: {
    "page.title": "Gotta (gotta-term) — 原生 Windows 终端 & hc (herdr) 客户端",
    "nav.hc": "hc 客户端",
    "nav.features": "特性",
    "nav.download": "下载",
    "hero.pill_meta": "Windows 10/11 · 原生 Go · hc 客户端",
    "hero.title": "原生 Windows 终端，也是开箱即用的 hc 客户端",
    "hero.subtitle":
      "基于 Go、MyGo 原生 UI 与内置 Windows Terminal ConPTY 打造，零 Electron 依赖。全面接管 herdr-core (hc) 多机空间，并集结构化命令块、编码 Agent 导航与文件/Git 面板。",
    "hero.cta_primary": "下载完整版（内置 hc）",
    "hero.cta_secondary": "基础安装包",
    "hero.footnote": "提供 x64 NSIS 安装包（默认不勾选桌面快捷方式）、便携版与内置 SHA-256 自动更新",
    "preview.nav_search": "筛选机器、空间或 Agent...",
    "preview.agents_title": "▾ Agents",
    "preview.git_changes": "变更 (3)",
    "preview.git_commits": "最近提交",
    "hc.badge": "HERDR CORE · HC CLIENT",
    "hc.title": "原生 herdr (hc) 桌面客户端",
    "hc.pitch":
      "不只是本地终端，更是为你管理本机、WSL 与远端 SSH 节点上持久终端会话的原生 Windows 控制台。",
    "hc.flow": "Windows Gotta  ⇄  本机 / WSL / SSH  ⇄  herdr-core (hc)",
    "hc.p1_title": "多机无缝接入",
    "hc.p1_desc":
      "一键直连本机、WSL 发行版及 SSH 主机上的 herdr-core，远端缺少核心时支持弹窗一键安装。",
    "hc.p2_title": "双向同步与会话保活",
    "hc.p2_desc":
      "空间、标签页与分屏与 herdr-app 文档双向实时同步；关闭客户端后远端终端与 Agent 继续运行，重连即恢复。",
    "hc.p3_title": "开箱即用，升级无忧",
    "hc.p3_desc":
      "完整版直接附带 Windows hc.exe 与 Linux x86_64/arm64 核心；独立精简升级包亦会自动保留已有 hc.exe。",
    "features.title": "核心能力",
    "features.subtitle": "克制而高效的原生工程细节",
    "f1.title": "纯原生性能与自动更新",
    "f1.desc":
      "直接编译为原生 Windows 可执行文件，内置 ConPTY 与 libghostty-vt，并支持 GitHub Releases SHA-256 校验自动更新。",
    "f2.title": "编码 Agent 实时状态导航",
    "f2.desc":
      "支持 22 种 Agent 规则与 OSC 7501 协议，单行图标与着色状态一眼分辨运行/待确认/完成，窗格悬停条不遮挡 TUI 按钮。",
    "f3.title": "文件树、编辑器与 Git 联动",
    "f3.desc":
      "按 Alt+1 / Alt+2 呼出文件浏览器与 Git 面板，跨本机、WSL 与复用 SSHFS 自动跟随当前焦点窗格目录。",
    "dl.title": "下载 Gotta",
    "dl.subtitle": "支持 Windows 10 / 11 (x64)，开箱即用",
    "dl.rec_badge": "推荐 · 完整 hc 版",
    "dl.std_badge": "独立精简版",
    "dl.port_badge": "免安装便携版",
    "dl.with_hc_desc":
      "附带 hc.exe 与 Linux herdr-core，推荐用于直接接入多机环境（默认不勾选桌面快捷方式）。",
    "dl.standalone_desc":
      "不含 hc 的标准 NSIS 安装包；若原目录已有 hc.exe，升级时会自动保留。",
    "dl.portable_desc":
      "单文件直接运行，支持应用内校验 SHA-256 原子替换升级。",
    "dl.btn_download": "立即下载",
    "dl.all_releases": "全部 GitHub Releases ↗",
    "dl.checksums": "校验和 SHA256SUMS.txt ↗",
    "dl.build_title": "从源码构建（Go 1.27.3+）",
    "dl.copy_cmd": "复制",
    "dl.copied_cmd": "已复制",
    "footer.note": "MIT 开源许可 · 个人独立维护（不接受外部 PR，欢迎阅读源码、使用及自行 Fork）。",
    "footer.arch": "架构说明",
    "footer.contrib": "贡献政策",
  },
  en: {
    "page.title": "Gotta (gotta-term) — Native Windows Terminal & First-Class hc Client",
    "nav.hc": "hc Client",
    "nav.features": "Features",
    "nav.download": "Download",
    "hero.pill_meta": "Windows 10/11 · Native Go · hc Client",
    "hero.title": "Native Windows Terminal & First-Class hc Client",
    "hero.subtitle":
      "Zero-Electron Windows terminal built in Go on MyGo and bundled ConPTY. Connects seamlessly to herdr-core (hc) multi-machine spaces with structured blocks, coding-agent tracking, and integrated Explorer/Git panels.",
    "hero.cta_primary": "Download (with hc)",
    "hero.cta_secondary": "Standalone Setup",
    "hero.footnote":
      "x64 NSIS installers (desktop shortcut unchecked by default), portable exe & SHA-256 auto-updates",
    "preview.nav_search": "Filter hosts, spaces, or agents...",
    "preview.agents_title": "▾ Agents",
    "preview.git_changes": "Changes (3)",
    "preview.git_commits": "Recent commits",
    "hc.badge": "HERDR CORE · HC CLIENT",
    "hc.title": "First-Class herdr (hc) Client",
    "hc.pitch":
      "More than a local terminal — a fast native Windows frontend for persistent sessions across this machine, WSL, and remote SSH hosts.",
    "hc.flow": "Windows Gotta  ⇄  Local / WSL / SSH  ⇄  herdr-core (hc)",
    "hc.p1_title": "Instant Multi-Host Connect",
    "hc.p1_desc":
      "Connect straight to local, WSL, and SSH herdr-core hosts — with one-click remote deployment when missing.",
    "hc.p2_title": "Two-Way Sync & Session Persistence",
    "hc.p2_desc":
      "Spaces, tabs, and splits sync bidirectionally with herdr-app; remote terminals and agents keep running when you close the window.",
    "hc.p3_title": "Bundled & Upgrade-Safe",
    "hc.p3_desc":
      "The with-hc installer bundles Windows hc.exe and Linux x86_64/arm64 cores; standalone upgrades preserve any existing hc.exe.",
    "features.title": "Core Highlights",
    "features.subtitle": "Focused engineering for daily terminal & coding-agent workflows",
    "f1.title": "Native Speed & Auto-Updates",
    "f1.desc":
      "Compiles to a native Windows binary with bundled ConPTY and libghostty-vt, plus SHA-256 verified GitHub Releases auto-updates.",
    "f2.title": "Live Coding-Agent Navigator",
    "f2.desc":
      "Tracks 22 coding agents plus OSC 7501 in compact state-tinted rows; hover-only top pane cues never obscure TUI controls.",
    "f3.title": "Integrated Explorer, Editor & Git",
    "f3.desc":
      "Press Alt+1 / Alt+2 for a lazy file tree, tabbed editor, and Git panel that follow your focused Local, WSL, SSH, or hc pane.",
    "dl.title": "Download Gotta",
    "dl.subtitle": "Ready for Windows 10 / 11 (x64)",
    "dl.rec_badge": "Recommended",
    "dl.std_badge": "Standalone",
    "dl.port_badge": "Portable",
    "dl.with_hc_desc":
      "Bundles hc.exe and Linux herdr-core for immediate multi-host use (desktop shortcut unchecked by default).",
    "dl.standalone_desc":
      "Standard NSIS setup without hc; upgrades automatically preserve any existing hc.exe.",
    "dl.portable_desc":
      "Single portable executable with built-in SHA-256 verified self-replacement updates.",
    "dl.btn_download": "Download",
    "dl.all_releases": "All GitHub Releases ↗",
    "dl.checksums": "SHA256SUMS.txt ↗",
    "dl.build_title": "Build from source (Go 1.27.3+)",
    "dl.copy_cmd": "Copy",
    "dl.copied_cmd": "Copied",
    "footer.note": "MIT License · Personally maintained (external PRs not accepted; reading, builds & forks welcome).",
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
  const ver = (meta && meta.version) || "0.1.6";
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
  const railBtns = document.querySelectorAll(".rail-btn");
  const sidePanels = document.querySelectorAll("[data-side-panel]");

  railBtns.forEach((btn) => {
    btn.addEventListener("click", () => {
      const target = btn.dataset.side;
      railBtns.forEach((b) => b.classList.toggle("is-active", b === btn));
      sidePanels.forEach((p) => p.classList.toggle("is-active", p.dataset.sidePanel === target));
    });
  });

  document.querySelectorAll(".agent-row").forEach((row) => {
    row.addEventListener("click", () => {
      document.querySelectorAll(".agent-row").forEach((r) => r.classList.toggle("is-selected", r === row));
      const paneKey = row.dataset.focusAgent === "claude" ? "claude" : "codex";
      document.querySelectorAll(".term-pane").forEach((p) => {
        p.classList.toggle("is-focused", p.dataset.pane === paneKey);
      });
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
