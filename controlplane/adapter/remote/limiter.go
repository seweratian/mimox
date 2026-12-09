package remote

import (
	"sync"
	"time"
)

const (
	maxFailures   = 5
	lockout       = time.Minute
	failureWindow = 10 * time.Minute
	maxPeers      = 1024
)

// Limiter refuses a peer for a minute after five failed logins within ten
// minutes. It remembers at most 1024 peers; when full, forgetting the oldest
// entry keeps memory bounded.
type Limiter struct {
	mu    sync.Mutex
	peers map[string]*peer
}

type peer struct {
	failures int
	last     time.Time
	until    time.Time
}

// NewLimiter returns an empty limiter.
func NewLimiter() *Limiter { return &Limiter{peers: make(map[string]*peer)} }

// Blocked reports how long peer must still wait; zero when it may try.
func (l *Limiter) Blocked(addr string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.peers[addr]; p != nil && now.Before(p.until) {
		return p.until.Sub(now)
	}
	return 0
}

// Fail records a failed login from peer.
func (l *Limiter) Fail(addr string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	p := l.peers[addr]
	if p == nil {
		if len(l.peers) >= maxPeers {
			l.evict(now)
		}
		p = &peer{}
		l.peers[addr] = p
	}
	if now.Sub(p.last) > failureWindow {
		p.failures = 0
	}
	p.failures++
	p.last = now
	if p.failures >= maxFailures {
		p.until = now.Add(lockout)
		p.failures = 0
	}
}

// Succeed forgets peer's failures.
func (l *Limiter) Succeed(addr string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.peers, addr)
}

func (l *Limiter) evict(now time.Time) {
	var oldest string
	for addr, p := range l.peers {
		if now.Sub(p.last) > failureWindow && !now.Before(p.until) {
			delete(l.peers, addr)
			continue
		}
		if oldest == "" || p.last.Before(l.peers[oldest].last) {
			oldest = addr
		}
	}
	if len(l.peers) >= maxPeers {
		delete(l.peers, oldest)
	}
}
