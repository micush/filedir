package main

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedir/internal/web"
)

// slowAuth stands for PAM or a directory, which take a while: that is when parallel requests overlap.
type slowAuth struct {
	web.Authenticator
	asked atomic.Int32
}

func (a *slowAuth) Authenticate(service, user, pass string) error {
	a.asked.Add(1)
	time.Sleep(200 * time.Millisecond)
	return a.Authenticator.Authenticate(service, user, pass)
}

func davBurst(t *testing.T, e *siteEnv, pass string, n int) map[int]int {
	t.Helper()
	var mu sync.Mutex
	var wg sync.WaitGroup
	codes := map[int]int{}
	start := make(chan struct{})
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("OPTIONS", e.site.URL+"/dav/", nil)
			req.SetBasicAuth("pat", pass)
			<-start
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			mu.Lock()
			codes[res.StatusCode]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	return codes
}

// burstEnv is a site with the default limit of 3 failed sign-ins, and a password check that takes a while.
func burstEnv(t *testing.T) (*siteEnv, *slowAuth) {
	t.Helper()
	e := newSiteEnv(t, true)
	pol := *e.ws.Policy.Load()
	pol.MaxFailedLogins = 3
	e.ws.Policy.Store(&pol)
	a := &slowAuth{Authenticator: e.ws.Auth}
	e.ws.Auth = a
	return e, a
}

// A drive client sends many requests at once with one password.  When the remembered sign-in has run out they must
// not use up the allowance of failed logins between them.
func TestWebDAVParallelSignIn(t *testing.T) {
	e, a := burstEnv(t)
	if codes := davBurst(t, e, "pw", 12); codes[200] != 12 {
		t.Fatalf("right password, 12 at once: %v", codes)
	}
	if n := a.asked.Load(); n != 1 {
		t.Fatalf("the password was checked %d times, want once", n)
	}
}

// The same wrong password sent many times at once is one guess: it is checked once, and does not lock the person out.
func TestWebDAVParallelWrongPassword(t *testing.T) {
	e, a := burstEnv(t)
	if codes := davBurst(t, e, "wrong", 12); codes[401] != 12 {
		t.Fatalf("wrong password, 12 at once: %v", codes)
	}
	if n := a.asked.Load(); n != 1 {
		t.Fatalf("the password was checked %d times, want once", n)
	}
	if codes := davBurst(t, e, "pw", 1); codes[200] != 1 {
		t.Fatalf("right password afterwards: %v", codes)
	}
}
