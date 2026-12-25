package daemon

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gotta/internal/agentproto"
)

// EnableWebAPI starts Gotta's opt-in Companion HTTP + SSE server on listenAddr
// (e.g. "127.0.0.1:0", "0.0.0.0:7500", or a Tailscale address). All /api/*
// endpoints require the daemon bearer token via Authorization: Bearer <token>
// or ?token=<token>.
func (s *Server) EnableWebAPI(listenAddr string) error {
	listenAddr = strings.TrimSpace(listenAddr)
	if listenAddr == "" {
		return errors.New("daemon: web API listen address is empty")
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("daemon closed")
	}
	if s.webSrv != nil {
		cur := s.webAddr
		s.mu.Unlock()
		return fmt.Errorf("daemon: web API already enabled on %s", cur)
	}
	s.mu.Unlock()

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("daemon: web API listen %s: %w", listenAddr, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleCompanionUI)
	mux.HandleFunc("GET /api/info", s.requireWebAuth(s.handleWebInfo))
	mux.HandleFunc("GET /api/panes", s.requireWebAuth(s.handleWebPanes))
	mux.HandleFunc("GET /api/agents", s.requireWebAuth(s.handleWebAgents))
	mux.HandleFunc("GET /api/agents/{id}", s.requireWebAuth(s.handleWebAgentInspect))
	mux.HandleFunc("GET /api/events", s.requireWebAuth(s.handleWebEvents))
	mux.HandleFunc("GET /api/panes/{id}/capture", s.requireWebAuth(s.handleWebPaneCapture))
	mux.HandleFunc("POST /api/panes/{id}/send", s.requireWebAuth(s.handleWebPaneSend))
	mux.HandleFunc("POST /api/panes/{id}/send-key", s.requireWebAuth(s.handleWebPaneSendKey))
	mux.HandleFunc("POST /api/agents/{id}/approve", s.requireWebAuth(s.handleWebAgentApprove))
	mux.HandleFunc("POST /api/agents/{id}/send", s.requireWebAuth(s.handleWebAgentSend))

	webCtx, webCancel := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return webCtx },
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		webCancel()
		_ = ln.Close()
		return errors.New("daemon closed")
	}
	s.webLn = ln
	s.webSrv = srv
	s.webAddr = ln.Addr().String()
	s.webCancel = webCancel
	s.mu.Unlock()

	_ = s.persistState()
	s.logf("webapi.enabled addr=%s", ln.Addr().String())

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// DisableWebAPI stops the Companion HTTP + SSE server if running.
func (s *Server) DisableWebAPI() error {
	s.mu.Lock()
	srv := s.webSrv
	ln := s.webLn
	cancelWeb := s.webCancel
	s.webSrv = nil
	s.webLn = nil
	s.webAddr = ""
	s.webCancel = nil
	s.mu.Unlock()
	if cancelWeb != nil {
		cancelWeb()
	}
	if srv == nil {
		return nil
	}
	srv.SetKeepAlivesEnabled(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		err = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	_ = s.persistState()
	s.logf("webapi.disabled")
	return err
}

// WebAPIAddr returns the bound Companion HTTP address, or "" when disabled.
func (s *Server) WebAPIAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.webAddr
}

func (s *Server) checkWebToken(r *http.Request) bool {
	var cand string
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			cand = strings.TrimSpace(auth[7:])
		}
	}
	if cand == "" {
		cand = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if cand == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cand), []byte(s.token)) == 1
}

func (s *Server) requireWebAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if !s.checkWebToken(r) {
			writeWebJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func writeWebJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleWebInfo(w http.ResponseWriter, r *http.Request) {
	writeWebJSON(w, http.StatusOK, s.serverInfo())
}

func (s *Server) handleWebPanes(w http.ResponseWriter, r *http.Request) {
	panes, err := s.listPanes(strings.TrimSpace(r.URL.Query().Get("session")))
	if err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	if panes == nil {
		panes = []PaneInfo{}
	}
	writeWebJSON(w, http.StatusOK, panes)
}

func (s *Server) handleWebAgents(w http.ResponseWriter, r *http.Request) {
	agents := s.listAgents()
	if agents == nil {
		agents = []AgentInfo{}
	}
	writeWebJSON(w, http.StatusOK, agents)
}

func (s *Server) handleWebAgentInspect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.inspectAgent(id)
	if err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, res)
}

func (s *Server) handleWebEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeWebJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	subID, ch := s.addEventSub()
	defer s.removeEventSub(subID)

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCh:
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}

func (s *Server) handleWebPaneCapture(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	q := r.URL.Query()
	lines := 0
	if ls := strings.TrimSpace(q.Get("lines")); ls != "" {
		if n, err := strconv.Atoi(ls); err == nil && n > 0 {
			lines = n
		}
	}
	trim := q.Get("trim") == "1" || strings.EqualFold(q.Get("trim"), "true")
	unwrap := q.Get("unwrap") == "1" || strings.EqualFold(q.Get("unwrap"), "true")
	format := strings.TrimSpace(q.Get("format"))

	res, err := s.capturePane(CaptureRequest{
		Target: id,
		Lines:  lines,
		Trim:   trim,
		Format: format,
		Unwrap: unwrap,
	})
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(err.Error(), "invalid capture format") {
			status = http.StatusBadRequest
		}
		writeWebJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, res)
}

func (s *Server) handleWebPaneSend(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Text   string `json:"text"`
		Enter  bool   `json:"enter"`
		Submit bool   `json:"submit"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if err := s.sendPane(SendRequest{
		Target: id,
		Text:   body.Text,
		Enter:  body.Enter,
		Submit: body.Submit,
	}); err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWebPaneSendKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Key  string   `json:"key"`
		Keys []string `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	keys := body.Keys
	if len(keys) == 0 && strings.TrimSpace(body.Key) != "" {
		keys = []string{body.Key}
	}
	if len(keys) == 0 {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "keys required"})
		return
	}
	dp, err := s.resolvePane(id)
	if err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	var out []byte
	for _, k := range keys {
		b, kerr := KeyBytes(k)
		if kerr != nil {
			writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": kerr.Error()})
			return
		}
		out = append(out, b...)
	}
	if _, err := dp.Write(out); err != nil {
		writeWebJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWebAgentApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Allow      *bool  `json:"allow"`
		ApprovalID string `json:"approval_id"`
		OptionID   string `json:"option_id"`
		Label      string `json:"label"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	allow := true
	if body.Allow != nil {
		allow = *body.Allow
	}
	insp, err := s.inspectAgent(id)
	if err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	approvalID := strings.TrimSpace(body.ApprovalID)
	optionID := strings.TrimSpace(body.OptionID)
	label := strings.TrimSpace(body.Label)
	if approvalID == "" {
		if insp.Snapshot.PendingApproval == nil {
			writeWebJSON(w, http.StatusConflict, map[string]string{"error": "no pending approval for agent"})
			return
		}
		approvalID = insp.Snapshot.PendingApproval.ApprovalID
	}
	if optionID == "" && insp.Snapshot.PendingApproval != nil {
		for _, opt := range insp.Snapshot.PendingApproval.Options {
			if allow && (opt.Kind == "allow_once" || opt.Kind == "allow_always") {
				optionID = opt.ID
				if label == "" {
					label = opt.Label
				}
				break
			}
			if !allow && opt.Kind == "reject" {
				optionID = opt.ID
				if label == "" {
					label = opt.Label
				}
				break
			}
		}
	}
	if label == "" {
		if allow {
			label = "Allow"
		} else {
			label = "Deny"
		}
	}
	if _, err := s.agentAction(AgentActionRequest{
		Target: id,
		Req: agentproto.ProxyActionRequest{
			Action:     "respond_approval",
			ApprovalID: approvalID,
			OptionID:   optionID,
			Label:      label,
			Allow:      allow,
		},
	}); err != nil {
		writeWebJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, map[string]any{"ok": true, "approval_id": approvalID, "allow": allow})
}

func (s *Server) handleWebAgentSend(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Text  string `json:"text"`
		Steer bool   `json:"steer"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json body"})
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeWebJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	if _, err := s.agentAction(AgentActionRequest{
		Target: id,
		Req: agentproto.ProxyActionRequest{
			Action: "send_prompt",
			Text:   body.Text,
			Steer:  body.Steer,
		},
	}); err != nil {
		writeWebJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCompanionUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, companionHTML)
}

const companionHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<title>Gotta Companion</title>
<style>
:root{--bg:#0d1117;--panel:#161b22;--border:#30363d;--text:#e6edf3;--muted:#8b949e;--accent:#58a6ff;--ok:#3fb950;--warn:#d29922;--err:#f85149;--purple:#a371f7;--radius:10px}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--text);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;line-height:1.45}
header{position:sticky;top:0;z-index:10;background:rgba(13,17,23,.94);backdrop-filter:blur(8px);border-bottom:1px solid var(--border);padding:12px 16px;display:flex;align-items:center;justify-content:space-between;gap:12px}
.brand{display:flex;align-items:center;gap:10px;font-weight:700;font-size:16px}
.dot{width:10px;height:10px;border-radius:50%;background:var(--muted);display:inline-block}
.dot.live{background:var(--ok);box-shadow:0 0 8px var(--ok)}
.dot.err{background:var(--err)}
.pill{font-size:12px;padding:3px 8px;border-radius:999px;border:1px solid var(--border);color:var(--muted)}
main{max-width:1100px;margin:0 auto;padding:16px;display:grid;gap:16px}
.card{background:var(--panel);border:1px solid var(--border);border-radius:var(--radius);padding:14px}
.card h2{margin:0 0 10px;font-size:13px;text-transform:uppercase;letter-spacing:.06em;color:var(--muted);display:flex;justify-content:space-between;align-items:center}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(290px,1fr));gap:12px}
.item{background:var(--bg);border:1px solid var(--border);border-radius:8px;padding:12px;cursor:pointer;transition:border-color .15s}
.item:hover,.item.active{border-color:var(--accent)}
.item.blocked{border-color:var(--warn)}
.item.error{border-color:var(--err)}
.row{display:flex;align-items:center;justify-content:space-between;gap:8px}
.title{font-weight:600;font-size:14px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.meta{font-size:12px;color:var(--muted);margin-top:4px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.badge{font-size:11px;font-weight:600;padding:2px 7px;border-radius:999px;text-transform:uppercase}
.b-working{background:rgba(88,166,255,.15);color:var(--accent)}
.b-blocked{background:rgba(210,153,34,.18);color:var(--warn)}
.b-error{background:rgba(248,81,73,.18);color:var(--err)}
.b-done{background:rgba(63,185,80,.18);color:var(--ok)}
.b-idle{background:rgba(139,148,158,.15);color:var(--muted)}
.prog{height:4px;background:var(--border);border-radius:2px;margin-top:8px;overflow:hidden}
.prog>div{height:100%;background:var(--accent)}
.prog.err>div{background:var(--err)}
pre.screen{margin:0;background:#090c10;border:1px solid var(--border);border-radius:8px;padding:12px;font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:12px;line-height:1.35;max-height:52vh;overflow:auto;white-space:pre-wrap;word-break:break-word;color:#d0d7de}
.controls{display:flex;flex-wrap:wrap;gap:8px;margin-top:10px}
input[type=text],input[type=password]{flex:1;min-width:160px;background:var(--bg);color:var(--text);border:1px solid var(--border);border-radius:8px;padding:9px 11px;font-size:14px}
button{background:#21262d;color:var(--text);border:1px solid var(--border);border-radius:8px;padding:8px 12px;font-size:13px;font-weight:600;cursor:pointer}
button:hover{border-color:var(--accent)}
button.primary{background:var(--accent);color:#0d1117;border-color:var(--accent)}
button.allow{background:var(--ok);color:#0d1117;border-color:var(--ok)}
button.deny{background:var(--err);color:#fff;border-color:var(--err)}
.keys{display:flex;flex-wrap:wrap;gap:6px;margin-top:8px}
.keys button{padding:5px 9px;font-size:12px}
.hidden{display:none!important}
.alert-box{border-color:var(--warn);background:rgba(210,153,34,.08)}
.toast{position:fixed;bottom:16px;right:16px;background:var(--panel);border:1px solid var(--accent);border-radius:8px;padding:10px 14px;font-size:13px;max-width:340px;box-shadow:0 8px 24px rgba(0,0,0,.4)}
</style>
</head>
<body>
<header>
  <div class="brand"><span id="connDot" class="dot"></span><span>Gotta Companion</span><span id="hostPill" class="pill">offline</span></div>
  <div class="row">
    <button id="refreshBtn" title="Refresh">Refresh</button>
    <button id="logoutBtn" class="hidden">Disconnect</button>
  </div>
</header>
<main>
  <section id="authCard" class="card hidden">
    <h2>Connect to Daemon</h2>
    <p class="meta" style="white-space:normal;margin-bottom:10px">Enter the Gotta daemon bearer token (from <code>daemon.json</code> or paired link).</p>
    <div class="controls">
      <input id="tokenInput" type="password" placeholder="Bearer token...">
      <button id="connectBtn" class="primary">Connect</button>
    </div>
  </section>

  <section id="attentionCard" class="card alert-box hidden">
    <h2>Needs Attention <span id="attCount" class="pill">0</span></h2>
    <div id="attentionList" class="grid"></div>
  </section>

  <section id="agentsCard" class="card hidden">
    <h2>Structured Agents <span id="agentCount" class="pill">0</span></h2>
    <div id="agentsList" class="grid"></div>
  </section>

  <section id="panesCard" class="card hidden">
    <h2>Terminal Panes <span id="paneCount" class="pill">0</span></h2>
    <div id="panesList" class="grid"></div>
  </section>

  <section id="detailCard" class="card hidden">
    <h2 id="detailTitle">Inspector <button id="closeDetail">Close</button></h2>
    <pre id="detailScreen" class="screen"></pre>
    <div id="paneKeys" class="keys hidden">
      <button data-key="Enter">Enter</button>
      <button data-key="Esc">Esc</button>
      <button data-key="Ctrl+C">Ctrl+C</button>
      <button data-key="Tab">Tab</button>
      <button data-key="Up">Up</button>
      <button data-key="Down">Down</button>
      <button id="reloadCap">Reload Screen</button>
    </div>
    <div id="agentApproveBar" class="controls hidden">
      <button id="approveAllow" class="allow">Allow</button>
      <button id="approveDeny" class="deny">Deny</button>
    </div>
    <div class="controls">
      <input id="sendInput" type="text" placeholder="Type text or prompt...">
      <button id="sendBtn" class="primary">Submit</button>
    </div>
  </section>
</main>
<div id="toast" class="toast hidden"></div>
<script>
(() => {
  const $ = id => document.getElementById(id);
  let token = '';
  let info = null, panes = [], agents = [], selected = null, es = null;

  function loadToken() {
    const hash = new URLSearchParams(location.hash.replace(/^#/, ''));
    const qs = new URLSearchParams(location.search);
    const t = hash.get('token') || qs.get('token');
    if (t) {
      sessionStorage.setItem('gotta_token', t);
      history.replaceState(null, '', location.pathname);
      return t;
    }
    return sessionStorage.getItem('gotta_token') || '';
  }

  function showToast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(el._t);
    el._t = setTimeout(() => el.classList.add('hidden'), 3500);
  }

  async function api(path, opts = {}) {
    const headers = Object.assign({ 'Authorization': 'Bearer ' + token }, opts.headers || {});
    if (opts.body && !headers['Content-Type']) headers['Content-Type'] = 'application/json';
    const res = await fetch(path, Object.assign({}, opts, { headers }));
    if (res.status === 401) {
      disconnect(true);
      throw new Error('Unauthorized');
    }
    if (!res.ok) {
      const e = await res.json().catch(() => ({ error: res.statusText }));
      throw new Error(e.error || res.statusText);
    }
    return res.json();
  }

  function badgeClass(st) {
    if (!st) return 'b-idle';
    if (st === 'blocked') return 'b-blocked';
    if (st === 'error') return 'b-error';
    if (st === 'working') return 'b-working';
    if (st === 'done') return 'b-done';
    return 'b-idle';
  }

  function esc(s) {
    return String(s || '').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
  }

  function render() {
    if (!token) {
      $('authCard').classList.remove('hidden');
      $('attentionCard').classList.add('hidden');
      $('agentsCard').classList.add('hidden');
      $('panesCard').classList.add('hidden');
      $('detailCard').classList.add('hidden');
      $('logoutBtn').classList.add('hidden');
      return;
    }
    $('authCard').classList.add('hidden');
    $('logoutBtn').classList.remove('hidden');
    $('agentsCard').classList.remove('hidden');
    $('panesCard').classList.remove('hidden');

    if (info) {
      $('hostPill').textContent = info.host + ' · v' + info.version;
    }

    const att = [];
    for (const a of agents) {
      if (a.has_pending_approval || a.state === 'blocked' || a.state === 'error') att.push({ kind: 'agent', data: a });
    }
    for (const p of panes) {
      const st = p.status && p.status.state;
      if (st === 'blocked' || st === 'error') att.push({ kind: 'pane', data: p });
    }
    $('attCount').textContent = String(att.length);
    $('attentionCard').classList.toggle('hidden', att.length === 0);
    $('attentionList').innerHTML = att.map(x => {
      if (x.kind === 'agent') {
        const a = x.data;
        return '<div class="item blocked" data-open-agent="' + esc(a.id) + '">' +
          '<div class="row"><span class="title">' + esc(a.label || a.agent_name || a.id) + '</span><span class="badge b-blocked">' + esc(a.has_pending_approval ? 'approval' : a.state) + '</span></div>' +
          '<div class="meta">' + esc(a.activity || a.cwd || a.id) + '</div>' +
          (a.has_pending_approval ? '<div class="controls"><button class="allow" data-approve="' + esc(a.id) + '" data-allow="1">Allow</button><button class="deny" data-approve="' + esc(a.id) + '" data-allow="0">Deny</button></div>' : '') +
          '</div>';
      }
      const p = x.data;
      return '<div class="item ' + esc(p.status.state) + '" data-open-pane="' + esc(p.id) + '">' +
        '<div class="row"><span class="title">' + esc(p.label || p.title || p.id) + '</span><span class="badge ' + badgeClass(p.status.state) + '">' + esc(p.status.state) + '</span></div>' +
        '<div class="meta">' + esc(p.status.msg || p.cwd || p.id) + '</div></div>';
    }).join('');

    $('agentCount').textContent = String(agents.length);
    $('agentsList').innerHTML = agents.length ? agents.map(a => {
      const cls = a.has_pending_approval || a.state === 'blocked' ? 'blocked' : (a.state === 'error' ? 'error' : '');
      const act = selected && selected.kind === 'agent' && selected.id === a.id ? ' active' : '';
      return '<div class="item ' + cls + act + '" data-open-agent="' + esc(a.id) + '">' +
        '<div class="row"><span class="title">' + esc(a.label || a.agent_name || a.id) + '</span><span class="badge ' + badgeClass(a.state) + '">' + esc(a.state || 'idle') + '</span></div>' +
        '<div class="meta">' + esc((a.agent_name || a.agent_id) + (a.model ? ' · ' + a.model : '')) + '</div>' +
        '<div class="meta">' + esc(a.activity || a.cwd || '') + '</div></div>';
    }).join('') : '<div class="meta">No active structured agents.</div>';

    $('paneCount').textContent = String(panes.length);
    $('panesList').innerHTML = panes.length ? panes.map(p => {
      const st = (p.status && p.status.state) || (p.running ? 'idle' : 'exited');
      const cls = st === 'blocked' ? 'blocked' : (st === 'error' ? 'error' : '');
      const act = selected && selected.kind === 'pane' && selected.id === p.id ? ' active' : '';
      let progBar = '';
      if (p.progress_state > 0 && p.progress >= 0) {
        progBar = '<div class="prog ' + (p.progress_state === 2 ? 'err' : '') + '"><div style="width:' + Math.min(100, Math.max(0, p.progress)) + '%"></div></div>';
      }
      return '<div class="item ' + cls + act + '" data-open-pane="' + esc(p.id) + '">' +
        '<div class="row"><span class="title">' + esc(p.label || p.title || p.id) + '</span><span class="badge ' + badgeClass(st) + '">' + esc(st) + '</span></div>' +
        '<div class="meta">' + esc((p.status && p.status.msg) || p.cwd || p.id) + '</div>' + progBar + '</div>';
    }).join('') : '<div class="meta">No daemon panes.</div>';

    document.querySelectorAll('[data-open-pane]').forEach(el => {
      el.onclick = () => selectPane(el.getAttribute('data-open-pane'));
    });
    document.querySelectorAll('[data-open-agent]').forEach(el => {
      el.onclick = () => selectAgent(el.getAttribute('data-open-agent'));
    });
    document.querySelectorAll('[data-approve]').forEach(btn => {
      btn.onclick = async e => {
        e.stopPropagation();
        const id = btn.getAttribute('data-approve');
        const allow = btn.getAttribute('data-allow') === '1';
        try {
          await api('/api/agents/' + encodeURIComponent(id) + '/approve', { method: 'POST', body: JSON.stringify({ allow }) });
          showToast((allow ? 'Approved ' : 'Denied ') + id);
          refreshAll();
        } catch (err) { showToast(err.message); }
      };
    });
  }

  async function selectPane(id) {
    selected = { kind: 'pane', id };
    $('detailCard').classList.remove('hidden');
    $('paneKeys').classList.remove('hidden');
    $('agentApproveBar').classList.add('hidden');
    const p = panes.find(x => x.id === id);
    $('detailTitle').firstChild.textContent = 'Pane ' + (p ? (p.label || p.id) : id) + ' ';
    render();
    try {
      const cap = await api('/api/panes/' + encodeURIComponent(id) + '/capture?lines=120&trim=1');
      $('detailScreen').textContent = cap.text || '(empty screen)';
    } catch (err) { $('detailScreen').textContent = 'Error: ' + err.message; }
  }

  async function selectAgent(id) {
    selected = { kind: 'agent', id };
    $('detailCard').classList.remove('hidden');
    $('paneKeys').classList.add('hidden');
    render();
    try {
      const res = await api('/api/agents/' + encodeURIComponent(id));
      $('detailTitle').firstChild.textContent = 'Agent ' + (res.info.label || res.info.id) + ' (' + res.info.state + ') ';
      const pending = res.snapshot && res.snapshot.pending_approval;
      $('agentApproveBar').classList.toggle('hidden', !pending);
      const lines = [];
      if (pending) {
        lines.push('=== PENDING APPROVAL ===');
        lines.push((pending.tool_name || 'Approval') + ': ' + (pending.text || pending.command || pending.tool_detail || ''));
        lines.push('');
      }
      for (const e of ((res.snapshot && res.snapshot.entries) || []).slice(-12)) {
        lines.push('[' + e.kind + '] ' + (e.text || e.tool_name || ''));
      }
      $('detailScreen').textContent = lines.join('\n') || '(no messages yet)';
    } catch (err) { $('detailScreen').textContent = 'Error: ' + err.message; }
  }

  async function refreshAll() {
    if (!token) return;
    try {
      [info, panes, agents] = await Promise.all([api('/api/info'), api('/api/panes'), api('/api/agents')]);
      $('connDot').className = 'dot live';
      render();
      if (selected && selected.kind === 'pane') selectPane(selected.id);
      if (selected && selected.kind === 'agent') selectAgent(selected.id);
    } catch (err) {
      $('connDot').className = 'dot err';
    }
  }

  function connectSSE() {
    if (es) { es.close(); es = null; }
    if (!token) return;
    es = new EventSource('/api/events?token=' + encodeURIComponent(token));
    es.onopen = () => { $('connDot').className = 'dot live'; };
    es.onerror = () => { $('connDot').className = 'dot err'; };
    es.onmessage = e => {
      try {
        const ev = JSON.parse(e.data);
        if (ev.type === 'pane.notify' && ev.notify) {
          showToast((ev.notify.title ? ev.notify.title + ': ' : '') + (ev.notify.body || ''));
        }
        refreshAll();
      } catch (_) {}
    };
  }

  function disconnect(clearErr) {
    if (es) { es.close(); es = null; }
    token = '';
    sessionStorage.removeItem('gotta_token');
    $('connDot').className = 'dot';
    $('hostPill').textContent = 'offline';
    if (clearErr) showToast('Authentication required');
    render();
  }

  $('connectBtn').onclick = () => {
    token = $('tokenInput').value.trim();
    if (!token) return;
    sessionStorage.setItem('gotta_token', token);
    $('tokenInput').value = '';
    connectSSE();
    refreshAll();
  };
  $('logoutBtn').onclick = () => disconnect(false);
  $('refreshBtn').onclick = () => refreshAll();
  $('closeDetail').onclick = () => { selected = null; $('detailCard').classList.add('hidden'); render(); };
  $('reloadCap').onclick = () => { if (selected && selected.kind === 'pane') selectPane(selected.id); };
  $('paneKeys').querySelectorAll('[data-key]').forEach(btn => {
    btn.onclick = async () => {
      if (!selected || selected.kind !== 'pane') return;
      try {
        await api('/api/panes/' + encodeURIComponent(selected.id) + '/send-key', { method: 'POST', body: JSON.stringify({ keys: [btn.getAttribute('data-key')] }) });
        setTimeout(() => selectPane(selected.id), 150);
      } catch (err) { showToast(err.message); }
    };
  });
  $('approveAllow').onclick = async () => {
    if (!selected || selected.kind !== 'agent') return;
    await api('/api/agents/' + encodeURIComponent(selected.id) + '/approve', { method: 'POST', body: JSON.stringify({ allow: true }) });
    refreshAll();
  };
  $('approveDeny').onclick = async () => {
    if (!selected || selected.kind !== 'agent') return;
    await api('/api/agents/' + encodeURIComponent(selected.id) + '/approve', { method: 'POST', body: JSON.stringify({ allow: false }) });
    refreshAll();
  };
  $('sendBtn').onclick = async () => {
    const text = $('sendInput').value;
    if (!selected || !text) return;
    try {
      if (selected.kind === 'pane') {
        await api('/api/panes/' + encodeURIComponent(selected.id) + '/send', { method: 'POST', body: JSON.stringify({ text, submit: true }) });
        $('sendInput').value = '';
        setTimeout(() => selectPane(selected.id), 150);
      } else {
        await api('/api/agents/' + encodeURIComponent(selected.id) + '/send', { method: 'POST', body: JSON.stringify({ text }) });
        $('sendInput').value = '';
        setTimeout(() => selectAgent(selected.id), 200);
      }
    } catch (err) { showToast(err.message); }
  };
  $('sendInput').onkeydown = e => { if (e.key === 'Enter') $('sendBtn').click(); };

  token = loadToken();
  render();
  if (token) { connectSSE(); refreshAll(); }
})();
</script>
</body>
</html>
`
