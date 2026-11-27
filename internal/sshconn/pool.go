package sshconn

import "sync"

// Pool tracks shared SSH connections keyed by canonical (host, args) so a
// second pane, split, file explorer, editor, git panel, paste uploader or mux
// probe on the same target reuses the live authenticated transport instead of
// opening a separate connection.
type Pool struct {
	mu      sync.Mutex
	clients map[string]*Client
}

// NewPool creates an empty connection pool.
func NewPool() *Pool {
	return &Pool{clients: map[string]*Client{}}
}

// Get returns an existing connecting or live Client for (host, args), or nil.
// Dead or failed clients are automatically evicted.
func (p *Pool) Get(host string, args []string) *Client {
	if p == nil || host == "" {
		return nil
	}
	key := TargetKey(host, args)
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.clients[key]
	if c == nil {
		return nil
	}
	select {
	case <-c.Done():
		delete(p.clients, key)
		return nil
	default:
		return c
	}
}

// GetByHost returns any live or connecting Client whose Host matches host
// (used when a caller like Explorer's root picker knows only the host alias).
func (p *Pool) GetByHost(host string) *Client {
	if p == nil || host == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.clients[TargetKey(host, nil)]; c != nil {
		select {
		case <-c.Done():
			delete(p.clients, c.Key)
		default:
			return c
		}
	}
	for k, c := range p.clients {
		select {
		case <-c.Done():
			delete(p.clients, k)
			continue
		default:
		}
		if c.Host == host {
			return c
		}
	}
	return nil
}

// Acquire returns a reusable connecting/live Client for (host, args) when one
// exists (reused=true), or atomically creates and registers a fresh Client.
func (p *Pool) Acquire(host, sshBin string, args []string) (c *Client, reused bool) {
	if p == nil {
		return NewClient(host, sshBin, args), false
	}
	key := TargetKey(host, args)
	p.mu.Lock()
	if p.clients == nil {
		p.clients = map[string]*Client{}
	}
	if existing := p.clients[key]; existing != nil {
		select {
		case <-existing.Done():
			delete(p.clients, key)
		default:
			p.mu.Unlock()
			return existing, true
		}
	}
	c = NewClient(host, sshBin, args)
	p.clients[key] = c
	p.mu.Unlock()
	go func() {
		<-c.Done()
		p.mu.Lock()
		if p.clients[key] == c {
			delete(p.clients, key)
		}
		p.mu.Unlock()
	}()
	return c, false
}

// Register stores c in the pool and removes it automatically once c.Done closes.
func (p *Pool) Register(c *Client) {
	if p == nil || c == nil {
		return
	}
	p.mu.Lock()
	if p.clients == nil {
		p.clients = map[string]*Client{}
	}
	p.clients[c.Key] = c
	p.mu.Unlock()
	go func() {
		<-c.Done()
		p.mu.Lock()
		if p.clients[c.Key] == c {
			delete(p.clients, c.Key)
		}
		p.mu.Unlock()
	}()
}

// Prune closes any pooled Client that keep(c) returns false for — called when
// tabs/panes close so unused SSH connections do not linger indefinitely while
// connections still held by another pane, the explorer, or an open editor stay
// alive.
func (p *Pool) Prune(keep func(*Client) bool) {
	if p == nil {
		return
	}
	var drop []*Client
	p.mu.Lock()
	for k, c := range p.clients {
		if !keep(c) {
			delete(p.clients, k)
			drop = append(drop, c)
		}
	}
	p.mu.Unlock()
	for _, c := range drop {
		_ = c.Close()
	}
}

// CloseAll closes every pooled connection.
func (p *Pool) CloseAll() {
	p.Prune(func(*Client) bool { return false })
}
