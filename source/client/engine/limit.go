package engine

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Limiter keeps what passes through it, all transfers together, under a speed.  The speed may be changed while they run.
type Limiter struct {
	bps  atomic.Int64 // bytes a second; 0: no limit
	mu   sync.Mutex
	next time.Time // when what has been let through is paid for
}

// slice is the most that passes in one step, so that a slow limit is a steady trickle and not a stop and a burst.
const slice = 16 << 10

// SetMbps sets the speed in millions of bits a second; 0 or less: no limit.
func (l *Limiter) SetMbps(mbps int) { l.bps.Store(int64(max(mbps, 0)) * 125000) }

// wait holds the caller until n more bytes fit under the limit.
func (l *Limiter) wait(ctx context.Context, n int) error {
	bps := l.bps.Load()
	if bps <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(int64(n) * int64(time.Second) / bps))
	d := l.next.Sub(now)
	l.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// through reads r no faster than l allows; no limiter: r as it is.
func (l *Limiter) through(ctx context.Context, r io.Reader) io.Reader {
	if l == nil {
		return r
	}
	return &limited{ctx, l, r}
}

type limited struct {
	ctx context.Context
	l   *Limiter
	r   io.Reader
}

func (r *limited) Read(p []byte) (int, error) {
	if len(p) > slice && r.l.bps.Load() > 0 {
		p = p[:slice]
	}
	n, err := r.r.Read(p)
	if n > 0 {
		if werr := r.l.wait(r.ctx, n); werr != nil {
			return n, werr
		}
	}
	return n, err
}
