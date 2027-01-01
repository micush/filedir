package engine

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l := &Limiter{}
	l.SetMbps(8) // a million bytes a second
	start := time.Now()
	var wg sync.WaitGroup
	for n := 0; n < 4; n++ { // together, not each
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n, err := io.Copy(io.Discard, l.through(context.Background(), bytes.NewReader(make([]byte, 100000)))); n != 100000 || err != nil {
				t.Error(n, err)
			}
		}()
	}
	wg.Wait()
	if d := time.Since(start); d < 380*time.Millisecond || d > 2*time.Second {
		t.Errorf("400 kB at 1 MB/s took %v", d)
	}
	l.SetMbps(0)
	start = time.Now()
	io.Copy(io.Discard, l.through(context.Background(), bytes.NewReader(make([]byte, 10<<20))))
	if d := time.Since(start); d > time.Second {
		t.Errorf("without a limit: %v", d)
	}
}
