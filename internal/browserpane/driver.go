package browserpane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrUserTookOver is returned to agent callers whenever the human currently
// holds control of the browser pane.
var ErrUserTookOver = errors.New("user_took_over")

// ErrNoWebView is returned when a driver command runs without a live WebView.
var ErrNoWebView = errors.New("browser webview is not active")

// BatchStep is one atomic step executed inside browser_batch.
type BatchStep struct {
	Action    string `json:"action"` // open, click, type, scroll, wait, eval, back, forward, reload
	URL       string `json:"url,omitempty"`
	Ref       string `json:"ref,omitempty"`
	Selector  string `json:"selector,omitempty"`
	Text      string `json:"text,omitempty"`
	Clear     bool   `json:"clear,omitempty"`
	Submit    bool   `json:"submit,omitempty"`
	Dir       string `json:"dir,omitempty"` // up, down, top, bottom
	Amount    int    `json:"amount,omitempty"`
	JS        string `json:"js,omitempty"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

// BatchStepResult summarizes one executed step of a batch.
type BatchStepResult struct {
	Index  int    `json:"index"`
	Action string `json:"action"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// SetAgentAttached marks that an MCP agent bridge is bound to this browser pane.
// When true, the toolbar shows the compact Take Over / Hand Back control.
func (p *Pane) SetAgentAttached(v bool) {
	p.mu.Lock()
	p.agentAttached = v
	if !v {
		p.userTookOver = false
		p.takeoverReason = ""
	}
	p.mu.Unlock()
	p.invalidate()
}

// AgentAttached reports whether an agent bridge is attached to this pane.
func (p *Pane) AgentAttached() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agentAttached
}

// IsUserControlling reports whether the human has taken control from the agent.
func (p *Pane) IsUserControlling() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.userTookOver
}

// TakeoverReason returns the optional short reason shown when waiting on the user.
func (p *Pane) TakeoverReason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.takeoverReason
}

// TakeOver pauses agent browser control and hands the pane to the human user.
func (p *Pane) TakeOver(reason string) {
	p.mu.Lock()
	p.userTookOver = true
	p.takeoverReason = strings.TrimSpace(reason)
	p.mu.Unlock()
	p.invalidate()
}

// HandBack returns browser control to the agent keeping the current page and cookies.
func (p *Pane) HandBack() {
	p.mu.Lock()
	p.userTookOver = false
	p.takeoverReason = ""
	p.mu.Unlock()
	p.invalidate()
}

// WaitReady waits briefly for the native WebView to finish lazy initialization
// (for example right after an agent calls browser_open).
func (p *Pane) WaitReady(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		p.mu.Lock()
		wv := p.wv
		errMsg := p.errMsg
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return ErrNoWebView
		}
		if errMsg != "" {
			return errors.New(errMsg)
		}
		if wv != nil && !wv.IsDestroyed() {
			return nil
		}
		if time.Now().After(deadline) {
			return ErrNoWebView
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
}

// CheckAgentAllowed returns ErrUserTookOver if the user currently owns the pane.
func (p *Pane) CheckAgentAllowed() error {
	if p.IsUserControlling() {
		return ErrUserTookOver
	}
	return nil
}

// Eval runs JavaScript inside the live WebView if the user has not taken over.
func (p *Pane) Eval(ctx context.Context, js string) (any, error) {
	if err := p.CheckAgentAllowed(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	wv := p.wv
	p.mu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return nil, ErrNoWebView
	}
	return wv.Page().EvalContext(ctx, js)
}

// CapturePNG captures the current rendered page as a PNG byte slice.
func (p *Pane) CapturePNG() ([]byte, error) {
	p.mu.Lock()
	wv := p.wv
	p.mu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return nil, ErrNoWebView
	}
	return wv.CapturePage()
}

// SnapshotJS returns a compact, deterministic, ref-numbered interactive DOM
// snapshot suitable for high-efficiency LLM browser control (minimal tokens).
func SnapshotJS(maxRefs, maxText int) string {
	if maxRefs <= 0 {
		maxRefs = 60
	}
	if maxText <= 0 {
		maxText = 1200
	}
	return fmt.Sprintf(`(() => {
  const MAX_REFS = %d;
  const MAX_TEXT = %d;
  const sel = 'a[href],button,input,textarea,select,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="tab"],[role="menuitem"],[contenteditable="true"]';
  const els = Array.from(document.querySelectorAll(sel));
  document.querySelectorAll('[data-gotta-ref]').forEach(n => n.removeAttribute('data-gotta-ref'));
  const refs = [];
  let idx = 0;
  for (const el of els) {
    if (idx >= MAX_REFS) break;
    const r = el.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) continue;
    const st = getComputedStyle(el);
    if (st.visibility === 'hidden' || st.display === 'none') continue;
    idx++;
    const ref = 'e' + idx;
    el.setAttribute('data-gotta-ref', ref);
    const tag = el.tagName.toLowerCase();
    const role = el.getAttribute('role') || (tag === 'a' ? 'link' : tag === 'input' ? ('input:' + (el.type || 'text')) : tag);
    const rawLbl = (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.innerText || el.value || el.getAttribute('title') || '').replace(/\s+/g, ' ').trim();
    const item = { ref, role };
    if (rawLbl) item.label = rawLbl.slice(0, 80);
    if ((tag === 'input' || tag === 'textarea' || tag === 'select') && el.type !== 'password') {
      const v = (el.value || '').slice(0, 80);
      if (v) item.value = v;
    }
    if (el.disabled) item.disabled = true;
    if (el.checked) item.checked = true;
    if (tag === 'a' && el.href) item.href = el.href.slice(0, 120);
    refs.push(item);
  }
  const bodyText = (document.body ? (document.body.innerText || '') : '').replace(/\s+/g, ' ').trim().slice(0, MAX_TEXT);
  return JSON.stringify({ url: location.href, title: document.title, refs, text: bodyText });
})()`, maxRefs, maxText)
}

// Snapshot collects a compact ref-numbered DOM snapshot of the current page.
func (p *Pane) Snapshot(ctx context.Context) (map[string]any, error) {
	p.mu.Lock()
	wv := p.wv
	p.mu.Unlock()
	if wv == nil || wv.IsDestroyed() {
		return nil, ErrNoWebView
	}
	res, err := wv.Page().EvalContext(ctx, SnapshotJS(60, 1200))
	if err != nil {
		return nil, err
	}
	return decodeEvalObject(res), nil
}

func targetLookupJS(ref, selector string) (string, error) {
	ref = strings.TrimSpace(ref)
	selector = strings.TrimSpace(selector)
	if ref != "" {
		b, _ := json.Marshal(`[data-gotta-ref="` + ref + `"]`)
		return `document.querySelector(` + string(b) + `)`, nil
	}
	if selector != "" {
		b, _ := json.Marshal(selector)
		return `document.querySelector(` + string(b) + `)`, nil
	}
	return "", errors.New("missing ref or selector")
}

// Click clicks an element addressed by snapshot ref (e.g. "e3") or CSS selector.
func (p *Pane) Click(ctx context.Context, ref, selector string) error {
	lookup, err := targetLookupJS(ref, selector)
	if err != nil {
		return err
	}
	js := fmt.Sprintf(`(() => {
  const el = %s;
  if (!el) return JSON.stringify({ ok: false, error: "element not found" });
  el.scrollIntoView({ block: "center", inline: "nearest" });
  el.focus && el.focus();
  el.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true, cancelable: true }));
  el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
  el.dispatchEvent(new MouseEvent("mouseup", { bubbles: true, cancelable: true }));
  el.click();
  return JSON.stringify({ ok: true });
})()`, lookup)
	res, err := p.Eval(ctx, js)
	if err != nil {
		return err
	}
	return checkEvalOK(res)
}

// Type fills text into an input/textarea/contenteditable element, firing
// React/Vue-compatible input & change events, and optionally presses Enter.
func (p *Pane) Type(ctx context.Context, ref, selector, text string, clearFirst, submit bool) error {
	lookup, err := targetLookupJS(ref, selector)
	if err != nil {
		return err
	}
	txtJSON, _ := json.Marshal(text)
	js := fmt.Sprintf(`(() => {
  const el = %s;
  if (!el) return JSON.stringify({ ok: false, error: "element not found" });
  el.scrollIntoView({ block: "center", inline: "nearest" });
  el.focus && el.focus();
  const val = %s;
  const tag = el.tagName.toLowerCase();
  if (tag === "input" || tag === "textarea") {
    const proto = tag === "textarea" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, "value");
    const next = %t ? val : ((el.value || "") + val);
    if (desc && desc.set) desc.set.call(el, next); else el.value = next;
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  } else if (el.isContentEditable) {
    if (%t) el.textContent = val; else el.textContent = (el.textContent || "") + val;
    el.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: val }));
  } else {
    return JSON.stringify({ ok: false, error: "element is not editable" });
  }
  if (%t) {
    el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", code: "Enter", keyCode: 13, bubbles: true, cancelable: true }));
    el.dispatchEvent(new KeyboardEvent("keyup", { key: "Enter", code: "Enter", keyCode: 13, bubbles: true }));
    if (el.form && el.form.requestSubmit) el.form.requestSubmit();
  }
  return JSON.stringify({ ok: true });
})()`, lookup, string(txtJSON), clearFirst, clearFirst, submit)
	res, err := p.Eval(ctx, js)
	if err != nil {
		return err
	}
	return checkEvalOK(res)
}

// Scroll scrolls the page (or a target container) cleanly.
func (p *Pane) Scroll(ctx context.Context, dir string, amount int, ref, selector string) error {
	if amount <= 0 {
		amount = 520
	}
	low := strings.ToLower(strings.TrimSpace(dir))
	if low == "" {
		low = "down"
	}
	target := "window"
	if strings.TrimSpace(ref) != "" || strings.TrimSpace(selector) != "" {
		lk, err := targetLookupJS(ref, selector)
		if err != nil {
			return err
		}
		target = lk
	}
	js := fmt.Sprintf(`(() => {
  const t = %s;
  if (!t) return JSON.stringify({ ok: false, error: "scroll target not found" });
  const isWin = t === window;
  const maxY = isWin ? document.documentElement.scrollHeight : t.scrollHeight;
  switch (%q) {
    case "top": if (isWin) window.scrollTo(0, 0); else t.scrollTop = 0; break;
    case "bottom": if (isWin) window.scrollTo(0, maxY); else t.scrollTop = maxY; break;
    case "up": if (isWin) window.scrollBy(0, -%d); else t.scrollTop -= %d; break;
    default: if (isWin) window.scrollBy(0, %d); else t.scrollTop += %d; break;
  }
  return JSON.stringify({ ok: true });
})()`, target, low, amount, amount, amount, amount)
	res, err := p.Eval(ctx, js)
	if err != nil {
		return err
	}
	return checkEvalOK(res)
}

// Wait polls directly inside the browser until selector or text appears (or timeout).
func (p *Pane) Wait(ctx context.Context, selector, text string, timeoutMs int) (bool, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if timeoutMs > 20000 {
		timeoutMs = 20000
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	selJSON, _ := json.Marshal(strings.TrimSpace(selector))
	txtJSON, _ := json.Marshal(strings.TrimSpace(text))
	js := fmt.Sprintf(`(() => {
  const sel = %s, txt = %s;
  if (sel && document.querySelector(sel)) return JSON.stringify({ ok: true });
  if (txt && document.body && (document.body.innerText || "").includes(txt)) return JSON.stringify({ ok: true });
  if (!sel && !txt) return JSON.stringify({ ok: document.readyState === "complete" });
  return JSON.stringify({ ok: false });
})()`, string(selJSON), string(txtJSON))
	for {
		res, err := p.Eval(ctx, js)
		if err != nil {
			return false, err
		}
		if m := decodeEvalObject(res); m["ok"] == true {
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// RunBatch executes an ordered sequence of browser steps in one round-trip,
// stopping immediately on error or user takeover (Skydive-style efficiency).
func (p *Pane) RunBatch(ctx context.Context, steps []BatchStep) ([]BatchStepResult, error) {
	results := make([]BatchStepResult, 0, len(steps))
	for i, st := range steps {
		if err := p.CheckAgentAllowed(); err != nil {
			results = append(results, BatchStepResult{Index: i, Action: st.Action, OK: false, Error: err.Error()})
			return results, err
		}
		sr := BatchStepResult{Index: i, Action: st.Action}
		var err error
		switch strings.ToLower(strings.TrimSpace(st.Action)) {
		case "open", "navigate":
			p.Navigate(st.URL)
			err = p.WaitReady(ctx, 6*time.Second)
		case "click":
			err = p.Click(ctx, st.Ref, st.Selector)
		case "type", "fill":
			err = p.Type(ctx, st.Ref, st.Selector, st.Text, st.Clear, st.Submit)
		case "scroll":
			err = p.Scroll(ctx, st.Dir, st.Amount, st.Ref, st.Selector)
		case "wait":
			var found bool
			found, err = p.Wait(ctx, st.Selector, st.Text, st.TimeoutMs)
			if err == nil && !found {
				err = errors.New("wait timed out")
			}
			sr.Result = found
		case "eval":
			sr.Result, err = p.Eval(ctx, st.JS)
		case "back":
			p.mu.Lock()
			wv := p.wv
			p.mu.Unlock()
			if wv == nil || wv.IsDestroyed() {
				err = ErrNoWebView
			} else {
				wv.Page().GoBack()
			}
		case "forward":
			p.mu.Lock()
			wv := p.wv
			p.mu.Unlock()
			if wv == nil || wv.IsDestroyed() {
				err = ErrNoWebView
			} else {
				wv.Page().GoForward()
			}
		case "reload":
			p.mu.Lock()
			wv := p.wv
			p.mu.Unlock()
			if wv == nil || wv.IsDestroyed() {
				err = ErrNoWebView
			} else {
				wv.Page().Reload()
			}
		default:
			err = fmt.Errorf("unknown action %q", st.Action)
		}
		if err != nil {
			sr.OK = false
			sr.Error = err.Error()
			results = append(results, sr)
			return results, err
		}
		sr.OK = true
		results = append(results, sr)
	}
	return results, nil
}

func decodeEvalObject(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case string:
		var m map[string]any
		if json.Unmarshal([]byte(x), &m) == nil && m != nil {
			return m
		}
		return map[string]any{"value": x}
	default:
		return map[string]any{"value": v}
	}
}

func checkEvalOK(v any) error {
	m := decodeEvalObject(v)
	if ok, exists := m["ok"].(bool); exists && !ok {
		if msg, _ := m["error"].(string); msg != "" {
			return errors.New(msg)
		}
		return errors.New("browser action failed")
	}
	return nil
}
