package hc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// SubscribeParams narrows the event stream: one terminal, one parent's
// children, or terminals carrying labels. Empty subscribes to all.
type SubscribeParams struct {
	Terminal   string            `json:"terminal,omitempty"`
	ChildrenOf string            `json:"children_of,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// Subscription is one live view of the runtime: a snapshot to start
// from, then events that patch it. It keeps the patched set so a UI can
// read terminals without re-listing on every frame.
type Subscription struct {
	c   *Conn
	ch  *uint32
	seq int64

	mu        sync.Mutex
	terminals map[string]*Terminal
	order     []string
	buf       []byte // a partial line from the previous DATA frame

	// OnChange runs on the reader goroutine for every applied event.
	OnChange func(ev Event)
	// OnSeq runs for heartbeats and missed snapshots.
	OnSeq func(seq int64)
}

// Subscribe opens the stream and applies the snapshot it starts with.
func (c *Conn) Subscribe(ctx context.Context, p SubscribeParams) (*Subscription, error) {
	params := map[string]any{}
	if p.Terminal != "" {
		params["terminal"] = p.Terminal
	}
	if p.ChildrenOf != "" {
		params["children_of"] = p.ChildrenOf
	}
	if len(p.Labels) > 0 {
		params["labels"] = p.Labels
	}
	var res SubscribeResult
	if err := c.Call(ctx, "events.subscribe", params, &res); err != nil {
		return nil, err
	}
	s := &Subscription{c: c, ch: res.Channel, seq: res.Seq, terminals: map[string]*Terminal{}}
	for i := range res.Terminals {
		t := res.Terminals[i]
		s.terminals[t.Address] = &t
		s.order = append(s.order, t.Address)
	}
	if res.Channel != nil {
		c.register(*res.Channel, &Stream{
			c:        c,
			ch:       *res.Channel,
			onData:   s.handleLines,
			onClose:  func(string) {},
			onResize: nil,
		})
	} else {
		// Plain mode: notifications arrive on channel 0 itself.
		prev := c.OnEvent
		c.OnEvent = func(ev Event) {
			s.apply(ev)
			if prev != nil {
				prev(ev)
			}
		}
	}
	return s, nil
}

// handleLines parses one chunk of the event channel: JSON messages, one
// per line. A chunk may carry several lines, or half of one — a DATA
// frame boundary is not a line boundary.
func (s *Subscription) handleLines(b []byte) {
	s.mu.Lock()
	s.buf = append(s.buf, b...)
	data := s.buf
	// Keep the unterminated tail for the next chunk.
	cut := strings.LastIndexByte(string(data), '\n')
	if cut < 0 {
		s.mu.Unlock()
		return
	}
	pending := append([]byte(nil), data[cut+1:]...)
	s.buf = pending
	data = data[:cut]
	s.mu.Unlock()

	for _, line := range splitLines(data) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var msg struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Seq    int64           `json:"seq"`
			Type   string          `json:"type"`
			Term   string          `json:"terminal"`
			Data   json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "event":
			var ev Event
			if err := json.Unmarshal(msg.Params, &ev); err != nil {
				continue
			}
			s.apply(ev)
		case "heartbeat":
			var hb struct {
				Seq int64 `json:"seq"`
			}
			_ = json.Unmarshal(msg.Params, &hb)
			s.mu.Lock()
			s.seq = hb.Seq
			s.mu.Unlock()
			if s.OnSeq != nil {
				s.OnSeq(hb.Seq)
			}
		case "missed":
			// History overran: the core sends a fresh snapshot here, and
			// everything at or below its seq must be dropped.
			var snap SubscribeResult
			if err := json.Unmarshal(msg.Params, &snap); err == nil {
				s.mu.Lock()
				s.terminals = map[string]*Terminal{}
				s.order = nil
				for i := range snap.Terminals {
					t := snap.Terminals[i]
					s.terminals[t.Address] = &t
					s.order = append(s.order, t.Address)
				}
				s.seq = snap.Seq
				s.mu.Unlock()
			}
		case "":
			// A bare Event object (no JSON-RPC envelope).
			ev := Event{Seq: msg.Seq, Type: msg.Type, Terminal: msg.Term, Data: msg.Data}
			if ev.Type != "" {
				s.apply(ev)
			}
		}
	}
}

func splitLines(b []byte) []string {
	var out []string
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] == '\n' {
			out = append(out, string(b[start:i]))
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, string(b[start:]))
	}
	return out
}

// apply patches the local set with one event, following the table in
// the protocol docs: events are invalidations of a snapshot, never a
// replacement for it.
func (s *Subscription) apply(ev Event) {
	s.mu.Lock()
	if ev.Seq > 0 && ev.Seq <= s.seq {
		s.mu.Unlock()
		return // already covered by the snapshot we started from
	}
	if ev.Seq > s.seq {
		s.seq = ev.Seq
	}
	addr := ev.Terminal
	switch ev.Type {
	case "created", "restarted":
		var t Terminal
		if err := json.Unmarshal(ev.Data, &t); err == nil && t.Address != "" {
			if _, seen := s.terminals[t.Address]; !seen {
				s.order = append(s.order, t.Address)
			}
			s.terminals[t.Address] = &t
		}
	case "removed":
		delete(s.terminals, addr)
		s.dropOrder(addr)
	case "lost":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Reason     *string `json:"reason"`
				ExitCode   *int    `json:"exit_code"`
				Signal     *int    `json:"signal"`
				FinishedMS *int64  `json:"finished_ms"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Reason, t.ExitCode, t.Signal, t.FinishedMS = d.Reason, d.ExitCode, d.Signal, d.FinishedMS
			t.PID, t.Foreground = nil, nil
		}
	case "finished":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Reason     *string `json:"reason"`
				ExitCode   *int    `json:"exit_code"`
				Signal     *int    `json:"signal"`
				FinishedMS *int64  `json:"finished_ms"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.State = "finished"
			t.Reason, t.ExitCode, t.Signal, t.FinishedMS = d.Reason, d.ExitCode, d.Signal, d.FinishedMS
			t.PID, t.Foreground = nil, nil
			t.Status = nil
		}
	case "keep":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Keep bool `json:"keep"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Keep = d.Keep
		}
	case "status":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Status   *Status           `json:"status"`
				Records  map[string]Status `json:"records"`
				Reported bool              `json:"reported"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Status, t.Records, t.Reported = d.Status, d.Records, d.Reported
		}
	case "turn":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Turn int `json:"turn"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Turn = d.Turn
		}
	case "title":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Title = d.Title
		}
	case "labels":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Labels map[string]string `json:"labels"`
				Record *Terminal         `json:"record"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			if d.Labels != nil {
				t.Labels = d.Labels
			}
			if d.Record != nil {
				if _, seen := s.terminals[d.Record.Address]; !seen {
					s.order = append(s.order, d.Record.Address)
				}
				s.terminals[d.Record.Address] = d.Record
			}
		}
	case "size":
		if t := s.terminals[addr]; t != nil {
			var d struct {
				Cols int `json:"cols"`
				Rows int `json:"rows"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			t.Cols, t.Rows = d.Cols, d.Rows
		}
	case "foreground":
		if t := s.terminals[addr]; t != nil {
			if string(ev.Data) == "null" {
				t.Foreground = nil
			} else {
				var f Foreground
				if err := json.Unmarshal(ev.Data, &f); err == nil {
					t.Foreground = &f
				}
			}
		}
	}
	s.mu.Unlock()
	if s.OnChange != nil {
		s.OnChange(ev)
	}
}

func (s *Subscription) dropOrder(addr string) {
	for i, a := range s.order {
		if a == addr {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// Terminals is the current set, in the core's order.
func (s *Subscription) Terminals() []Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Terminal, 0, len(s.order))
	for _, a := range s.order {
		if t, ok := s.terminals[a]; ok {
			out = append(out, *t)
		}
	}
	return out
}

// Get finds one patched terminal.
func (s *Subscription) Get(addr string) *Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.terminals[addr]; ok {
		cp := *t
		return &cp
	}
	return nil
}

// Seq is the highest event sequence applied.
func (s *Subscription) Seq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// Close stops the subscription's stream.
func (s *Subscription) Close() error {
	if s.ch == nil {
		return nil
	}
	s.c.unregister(*s.ch)
	return s.c.writeFrame(*s.ch, kindClose, nil)
}

// Children builds the parent/child forest a tree view draws: roots are
// terminals without a parent here, children hang off theirs by address.
// A terminal whose parent is not in the set is a root.
func Children(ts []Terminal) (roots []Terminal, kids map[string][]Terminal) {
	known := make(map[string]bool, len(ts))
	for _, t := range ts {
		known[t.Address] = true
	}
	kids = map[string][]Terminal{}
	for _, t := range ts {
		if t.Parent != nil && *t.Parent != "" && known[*t.Parent] {
			kids[*t.Parent] = append(kids[*t.Parent], t)
			continue
		}
		roots = append(roots, t)
	}
	for k := range kids {
		list := kids[k]
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedMS < list[j].CreatedMS })
		kids[k] = list
	}
	sort.SliceStable(roots, func(i, j int) bool { return roots[i].CreatedMS < roots[j].CreatedMS })
	return roots, kids
}
