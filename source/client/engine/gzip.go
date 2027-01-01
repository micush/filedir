package engine

// Files go compressed (gzip, at its fastest) where that saves time: not what hardly shrinks, as photos, video and
// archives, and not over a link that is quicker than compressing is worth.

import (
	"bytes"
	"compress/gzip"
	"io"
	"sync/atomic"
	"time"
)

const (
	gzipLeast = 1 << 10  // less than this travels in one packet as it is
	gzipLook  = 64 << 10 // what is tried to see whether the rest is worth it
	gzipFast  = 20e6     // bytes a second on the network (160 Mbps): a link this quick is left alone
)

// compresses says whether to compress in the direction whose last speed is rate.
func (c *Client) compresses(rate *atomic.Int64) bool {
	return (c.plain == nil || !c.plain.Load()) && rate.Load() < gzipFast
}

// timed notes how fast the link was: sent is what crossed it for n bytes of a file.  (Counting the file's bytes
// would take what compresses well for a quick link.)  Small transfers are mostly waiting and say nothing of it.
func timed(rate *atomic.Int64, n, sent int64, start time.Time) {
	if d := time.Since(start); n >= 1<<20 && d > 0 {
		rate.Store(int64(float64(sent) / d.Seconds()))
	}
}

// tally counts what is read through it.
type tally struct {
	r io.Reader
	n int64
}

func (t *tally) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.n += int64(n)
	return n, err
}

// packed is b compressed, or nil when b is to go as it is.
func packed(b []byte) []byte {
	if len(b) < gzipLeast {
		return nil
	}
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	// from the middle: the start of many a file is a header that says little of the rest
	look := b
	if len(look) > gzipLook {
		look = b[(len(b)-gzipLook)/2:][:gzipLook]
	}
	z.Write(look)
	z.Close()
	if out.Len() > len(look)*9/10 {
		return nil
	}
	out.Reset()
	z.Reset(&out)
	z.Write(b)
	z.Close()
	if out.Len() >= len(b) {
		return nil
	}
	return out.Bytes()
}
