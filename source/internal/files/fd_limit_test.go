package files

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLimiterSpacesBytes(t *testing.T) {
	var l fdLimiter
	t0 := time.Now()
	l.wait(context.Background(), 10<<20) // no limit: at once
	if time.Since(t0) > 50*time.Millisecond {
		t.Fatal("waited with no limit")
	}
	l.set(16) // 2 MB/s
	t0 = time.Now()
	for i := 0; i < 32; i++ {
		l.wait(context.Background(), fdLimChunk) // 1 MiB in all
	}
	if d := time.Since(t0); d < 350*time.Millisecond || d > 900*time.Millisecond {
		t.Fatalf("1 MiB at 16 Mbit/s took %s (about half a second, less the burst)", d)
	}
	// the context ends a wait
	l.set(1)
	l.wait(context.Background(), 1<<20) // the schedule is now far ahead
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := l.wait(ctx, 1); err == nil {
		t.Fatal("a cancelled request kept waiting")
	}
}

func TestThrottleReaderAndWriter(t *testing.T) {
	var l fdLimiter
	l.set(16)
	data := bytes.Repeat([]byte("x"), 512<<10) // 0.25 s at 2 MB/s, less the burst
	t0 := time.Now()
	got, err := io.ReadAll(FdThrottleReader{bytes.NewReader(data), &l, context.Background()})
	if err != nil || len(got) != len(data) {
		t.Fatalf("read: %d %v", len(got), err)
	}
	if d := time.Since(t0); d < 120*time.Millisecond {
		t.Fatalf("512 KiB read in %s: not held to the rate", d)
	}
	rec := httptest.NewRecorder()
	l.set(16)
	t0 = time.Now()
	n, err := fdThrottleWriter{rec, &l, context.Background()}.Write(data)
	if err != nil || n != len(data) || rec.Body.Len() != len(data) {
		t.Fatalf("write: %d %v", n, err)
	}
	if d := time.Since(t0); d < 120*time.Millisecond {
		t.Fatalf("512 KiB written in %s: not held to the rate", d)
	}
}
