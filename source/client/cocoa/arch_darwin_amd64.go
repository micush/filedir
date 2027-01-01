package cocoa

import (
	"math"
	"runtime"
)

const intRegisters = 6

// Rect is an NSRect, in points.
type Rect struct{ X, Y, W, H float64 }

// msgRect sends a message whose last argument is a rectangle.  On this processor it is passed on the stack.
func msgRect(obj, sel uintptr, r Rect, ints ...uintptr) uintptr {
	f := &frame{fn: msgSend}
	all := append([]uintptr{obj, sel}, ints...)
	copy(f.x[:intRegisters], all) // never more than fit, before a rectangle
	for i, v := range []float64{r.X, r.Y, r.W, r.H} {
		f.stack[i] = uintptr(math.Float64bits(v))
	}
	f.call()
	return f.ret[0]
}

// getRect sends a message that answers with a rectangle, which here is written where the first argument says.
func getRect(obj, sel uintptr) Rect {
	r := &Rect{}
	Call(msgSendStret, Ptr(r), obj, sel)
	runtime.KeepAlive(r)
	return *r
}
