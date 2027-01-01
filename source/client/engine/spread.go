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
