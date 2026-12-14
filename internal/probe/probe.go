// Package probe measures server reachability and latency via TCP connect.
package probe

import (
	"context"
	"net"
	"sort"
	"sync"
	"time"

	"vgw/internal/sub"
)

type Result struct {
	ID  string `json:"id"`
	MS  int    `json:"ms"`
	OK  bool   `json:"ok"`
	Err string `json:"err,omitempty"`
}

type Pinger struct {
	mu      sync.RWMutex
	cache   map[string]Result
	e2e     map[string]Result
	clients *sync.Map // host:port -> *net.Conn pool not needed; kept simple
}

func New() *Pinger {
	return &Pinger{cache: map[string]Result{}, e2e: map[string]Result{}}
}

// PingTCP measures TCP connect latency to host:port.
func PingTCP(ctx context.Context, host string, port int) (time.Duration, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, itoa(port)))
	if err != nil {
		return 0, err
	}
	el := time.Since(start)
	c.Close()
	return el, nil
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}

// PingAll pings all nodes concurrently (bounded) and caches results.
func (p *Pinger) PingAll(ctx context.Context, nodes []sub.Node) map[string]Result {
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	out := map[string]Result{}
	var mu sync.Mutex
	for i := range nodes {
		n := nodes[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := Result{ID: n.ID}
			d, err := PingTCP(ctx, n.Host, n.Port)
			if err != nil {
				r.Err = err.Error()
			} else {
				r.OK = true
				r.MS = int(d.Milliseconds())
				if d.Milliseconds() == 0 {
					r.MS = 1
				}
			}
			mu.Lock()
			out[n.ID] = r
			mu.Unlock()
		}()
	}
	wg.Wait()
	p.mu.Lock()
	for id, r := range out {
		p.cache[id] = r
	}
	p.mu.Unlock()
	return out
}

// Cached returns known results.
func (p *Pinger) Cached() map[string]Result {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]Result, len(p.cache))
	for k, v := range p.cache {
		out[k] = v
	}
	return out
}

// Get returns one cached result.
func (p *Pinger) Get(id string) (Result, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	r, ok := p.cache[id]
	return r, ok
}

// Best returns the fastest OK node id (or "").
func Best(nodes []sub.Node, res map[string]Result) string {
	var cands []Result
	ids := map[string]bool{}
	for i := range nodes {
		ids[nodes[i].ID] = true
	}
	for id, r := range res {
		if r.OK && ids[id] {
			cands = append(cands, r)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].MS < cands[j].MS })
	if len(cands) == 0 {
		return ""
	}
	return cands[0].ID
}
