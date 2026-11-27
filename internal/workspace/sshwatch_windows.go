//go:build windows

package workspace

// Nested-ssh detection: a process-tree poll notices when an ssh client
// appears under a pane's shell, marks the session inline so foreign
// OSC 7 reports count as the remote cwd, recovers the target from the
// command line still in scrollback, and injects the OSC 7 hook.

import (
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gotta/internal/session"
	"gotta/internal/termview"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll") // a KnownDLL
	ntdll            = syscall.NewLazyDLL("ntdll.dll")
	procSnapshot     = kernel32.NewProc("CreateToolhelp32Snapshot")
	procP32First     = kernel32.NewProc("Process32FirstW")
	procP32Next      = kernel32.NewProc("Process32NextW")
	procOpenProcess  = kernel32.NewProc("OpenProcess")
	procCloseHandle  = kernel32.NewProc("CloseHandle")
	procNtQueryInfo  = ntdll.NewProc("NtQueryInformationProcess")
	invalidHandle    = ^uintptr(0)
)

type processEntry32 struct {
	dwSize              uint32
	cntUsage            uint32
	th32ProcessID       uint32
	th32DefaultHeapID   uintptr
	th32ModuleID        uint32
	cntThreads          uint32
	th32ParentProcessID uint32
	pcPriClassBase      int32
	dwFlags             uint32
	szExeFile           [260]uint16
}

// watchInlineSSH marks the session nested while an ssh client runs
// under the pane's shell — entering injects the OSC 7 hook, leaving
// clears the mark so the explorer returns to the local filesystem.
func watchInlineSSH(p *termview.Pane) {
	s := p.Sess
	pid := s.Pid()
	if pid == 0 {
		return
	}
	nested := false
	for !s.Exited() {
		if sshPid := sshUnderPid(pid); sshPid != 0 {
			if !nested {
				nested = true
				host, args := "", []string(nil)
				if cmd := procCommandLine(sshPid); cmd != "" {
					if h, a, ok := parseSSHLine(cmd); ok {
						host, args = h, a
					}
				}
				if host == "" {
					if t := s.InitTerm(); t != nil {
						host, args = sshTargetFromScreen(t.Text())
					}
				}
				s.SetInlineSSH(&session.InlineSSH{Host: host, Args: args})
				go sshIntegrate(s, s.CWD(), func() bool { return sshUnder(pid) })
			}
		} else if nested {
			nested = false
			s.SetInlineSSH(nil)
		}
		time.Sleep(1500 * time.Millisecond)
	}
}

// sshUnder reports whether an ssh.exe process is a descendant of pid.
func sshUnder(pid int) bool { return sshUnderPid(pid) != 0 }

// sshUnderPid returns the PID of a descendant ssh client under pid, or 0.
func sshUnderPid(pid int) int {
	snap, _, _ := procSnapshot.Call(2 /* TH32CS_SNAPPROCESS */, 0)
	if snap == invalidHandle {
		return 0
	}
	defer syscall.CloseHandle(syscall.Handle(snap))
	parent := map[int]int{}
	var sshPids []int
	var e processEntry32
	e.dwSize = uint32(unsafe.Sizeof(e))
	r, _, _ := procP32First.Call(snap, uintptr(unsafe.Pointer(&e)))
	for r != 0 {
		name := syscall.UTF16ToString(e.szExeFile[:])
		p := int(e.th32ProcessID)
		parent[p] = int(e.th32ParentProcessID)
		if sshClientName(name) {
			sshPids = append(sshPids, p)
		}
		r, _, _ = procP32Next.Call(snap, uintptr(unsafe.Pointer(&e)))
	}
	for _, sp := range sshPids {
		for p, hops := sp, 0; p != 0 && hops < 32; hops++ {
			if p == pid {
				return sp
			}
			up, ok := parent[p]
			if !ok {
				break
			}
			p = up
		}
	}
	return 0
}

// sshClientName reports whether an image name is a supported ssh
// client — OpenSSH and trzsz-ssh today.
func sshClientName(name string) bool {
	return strings.EqualFold(name, "ssh.exe") || strings.EqualFold(name, "tssh.exe")
}

// procsUnder reports the image names of every process below pid in the
// toolhelp snapshot — the local half of the outline's mux probe.
func procsUnder(pid int) map[string]bool { return procsUnderFrom(pid, true) }

// procsUnderFrom is procsUnder with the process itself left out when
// self is false: asking "does this shell hold a child?" must not count
// the shell. The walk is the ancestor chain, every process that reaches
// pid within 32 hops; the hop limit is what keeps a corrupted parent
// chain from looping the sidebar's poll.
func procsUnderFrom(pid int, self bool) map[string]bool {
	parent, names := snapshotProcs()
	out := map[string]bool{}
	for p, name := range names {
		if p == pid && !self {
			continue
		}
		for q, hops := p, 0; q != 0 && hops < 32; hops++ {
			if q == pid {
				out[name] = true
				break
			}
			up, ok := parent[q]
			if !ok {
				break
			}
			q = up
		}
	}
	return out
}

// snapshotProcs is the whole toolhelp walk, done once per probe: every
// live pid with its parent and its image name.
func snapshotProcs() (parent map[int]int, names map[int]string) {
	parent, names = map[int]int{}, map[int]string{}
	snap, _, _ := procSnapshot.Call(2 /* TH32CS_SNAPPROCESS */, 0)
	if snap == invalidHandle {
		return
	}
	defer syscall.CloseHandle(syscall.Handle(snap))
	var e processEntry32
	e.dwSize = uint32(unsafe.Sizeof(e))
	r, _, _ := procP32First.Call(snap, uintptr(unsafe.Pointer(&e)))
	for r != 0 {
		p := int(e.th32ProcessID)
		parent[p] = int(e.th32ParentProcessID)
		names[p] = syscall.UTF16ToString(e.szExeFile[:])
		r, _, _ = procP32Next.Call(snap, uintptr(unsafe.Pointer(&e)))
	}
	return
}

// agentUnderTree inspects live descendant processes of rootPID inside one
// pre-captured process snapshot to identify a known agent CLI (or npm/python
// wrapper) without guessing states from plain shell/runtime processes.
func agentUnderTree(rootPID int, parent map[int]int, names map[int]string) string {
	if rootPID <= 0 || len(names) == 0 {
		return ""
	}
	bestDepth := -1
	bestAgent := ""
	for p, exe := range names {
		if p == rootPID {
			continue
		}
		depth, under := ancestorDepth(p, rootPID, parent)
		if !under {
			continue
		}
		if ag := directAgentExe(exe); ag != "" {
			if depth > bestDepth || (depth == bestDepth && ag < bestAgent) {
				bestDepth, bestAgent = depth, ag
			}
			continue
		}
		if interpreterExe(exe) {
			if cmd := procCommandLine(p); cmd != "" {
				if ag := agentFromCmdline(cmd); ag != "" {
					if depth > bestDepth || (depth == bestDepth && ag < bestAgent) {
						bestDepth, bestAgent = depth, ag
					}
				}
			}
		}
	}
	return bestAgent
}

func ancestorDepth(pid, root int, parent map[int]int) (int, bool) {
	for q, hops := pid, 0; q != 0 && hops < 32; hops++ {
		if q == root {
			return hops, true
		}
		up, ok := parent[q]
		if !ok {
			break
		}
		q = up
	}
	return 0, false
}

var directAgentBins = map[string]string{
	"agy":          "agy",
	"amp":          "amp",
	"aider":        "aider",
	"claude":       "claude",
	"cline":        "cline",
	"codex":        "codex",
	"copilot":      "copilot",
	"cursor-agent": "cursor",
	"devin":        "devin",
	"droid":        "droid",
	"gemini":       "gemini",
	"grok":         "grok",
	"hermes":       "hermes",
	"kimi":         "kimi",
	"kiro":         "kiro",
	"kiro-cli":     "kiro",
	"letta":        "letta",
	"maki":         "maki",
	"muse":         "muse",
	"opencode":     "opencode",
	"pi":           "pi",
	"qodercli":     "qodercli",
	"qwen":         "qwen",
}

func directAgentExe(exe string) string {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe")
	return directAgentBins[base]
}

func interpreterExe(exe string) bool {
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(exe)), ".exe") {
	case "node", "bun", "deno", "python", "python3":
		return true
	}
	return false
}

var cmdlineAgents = []struct {
	marker string
	agent  string
}{
	{"@openai/codex", "codex"},
	{"/codex.js", "codex"},
	{"/bin/codex", "codex"},
	{"@anthropic-ai/claude-code", "claude"},
	{"/claude-code/", "claude"},
	{"/bin/claude", "claude"},
	{"pi-coding-agent", "pi"},
	{"@mariozechner/pi", "pi"},
	{"@google/gemini-cli", "gemini"},
	{"/gemini-cli/", "gemini"},
	{"opencode-ai", "opencode"},
	{"/bin/opencode", "opencode"},
	{"@qwen-code/", "qwen"},
	{"/qwen-code/", "qwen"},
	{"@sourcegraph/amp", "amp"},
	{"/bin/amp", "amp"},
	{"@cline/", "cline"},
	{"cline-cli", "cline"},
	{"@letta-ai/letta-code", "letta"},
	{"letta-code", "letta"},
	{"@github/copilot", "copilot"},
	{"aider-chat", "aider"},
	{"/aider/", "aider"},
	{"grok-cli", "grok"},
	{"kiro-cli", "kiro"},
	{"kimi-cli", "kimi"},
}

func agentFromCmdline(cmd string) string {
	norm := strings.ReplaceAll(strings.ToLower(cmd), "\\", "/")
	for _, entry := range cmdlineAgents {
		if strings.Contains(norm, entry.marker) {
			return entry.agent
		}
	}
	return ""
}

type unicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        uintptr
}

// procCommandLine reads a process's command line via ProcessCommandLineInformation (60)
// using PROCESS_QUERY_LIMITED_INFORMATION (0x1000) without reading remote PEB offsets.
func procCommandLine(pid int) string {
	if pid <= 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]byte, 8192)
	var needed uint32
	const processCommandLineInfo = 60
	status, _, _ := procNtQueryInfo.Call(
		h,
		processCommandLineInfo,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&needed)),
	)
	if status != 0 || needed < uint32(unsafe.Sizeof(unicodeString{})) {
		return ""
	}
	us := (*unicodeString)(unsafe.Pointer(&buf[0]))
	if us.Length == 0 || us.Buffer == 0 {
		return ""
	}
	start := uintptr(unsafe.Pointer(&buf[0]))
	if us.Buffer < start {
		return ""
	}
	off := int(us.Buffer - start)
	n := int(us.Length)
	if off < 0 || n <= 0 || off+n > len(buf) {
		return ""
	}
	u16 := make([]uint16, n/2)
	for i := range u16 {
		u16[i] = uint16(buf[off+i*2]) | uint16(buf[off+i*2+1])<<8
	}
	return syscall.UTF16ToString(u16)
}

// sshTargetFromScreen finds the most recent `ssh`/`tssh …` command in
// the scrollback text and parses its target and connection flags.
func sshTargetFromScreen(text string) (string, []string) {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if host, args, ok := parseSSHLine(lines[i]); ok {
			return host, args
		}
	}
	return "", nil
}

// sshValuedFlags are the ssh options that carry a value and still
// make sense on the batch calls the explorer makes.
var sshValuedFlags = map[string]bool{
	"-p": true, "-l": true, "-i": true, "-o": true,
	"-F": true, "-J": true, "-b": true, "-c": true,
	"-m": true, "-B": true, "-S": true, "-W": true,
}

// parseSSHLine extracts the target and passthrough flags from a typed
// `ssh [opts] target`/`tssh …` command — behavioral flags drop.
func parseSSHLine(line string) (host string, args []string, ok bool) {
	f := splitCmdFields(line)
	idx := -1
	for i, tok := range f {
		base := strings.ToLower(filepath.Base(strings.Trim(tok, `"'`)))
		switch base {
		case "ssh", "ssh.exe", "tssh", "tssh.exe":
			idx = i
		}
	}
	if idx < 0 || idx == len(f)-1 {
		return "", nil, false
	}
	f = f[idx+1:]
	for i := 0; i < len(f); i++ {
		tok := strings.Trim(f[i], `"'`)
		if strings.HasPrefix(tok, "-") {
			name := tok
			if j := strings.IndexByte(tok, '='); j > 0 {
				name = tok[:j]
			}
			if sshValuedFlags[name] {
				args = append(args, tok)
				if !strings.Contains(tok, "=") && i+1 < len(f) {
					i++
					args = append(args, strings.Trim(f[i], `"'`))
				}
			}
			continue
		}
		if host == "" {
			host = tok
		}
	}
	return host, args, host != ""
}

// splitCmdFields splits a command line keeping quoted segments (such as
// "C:\Program Files\OpenSSH\ssh.exe") together.
func splitCmdFields(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
