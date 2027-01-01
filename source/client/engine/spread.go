package engine

import (
	"math/rand"
	"time"
)

// Spread is d, longer or shorter by up to a fifth: clients that started together, or came back together, do not stay
// in step and ask the server all at once.
func Spread(d time.Duration) time.Duration {
	return d - d/5 + time.Duration(rand.Int63n(int64(2*(d/5))+1))
}

// Wait is how long to rest between passes: about every, and no less than twenty times what looking the folders over took,
// so that a very large folder is not looked over without end.  Changes the system tells of do not wait for it.
func Wait(every, took time.Duration) time.Duration {
	return max(Spread(every), min(20*took, 15*time.Minute))
}
