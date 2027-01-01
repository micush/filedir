package cocoa

const intRegisters = 8

// Rect is an NSRect, in points.
type Rect struct{ X, Y, W, H float64 }

// msgRect sends a message whose last argument is a rectangle.
func msgRect(obj, sel uintptr, r Rect, ints ...uintptr) uintptr {
	ret, _ := CallF(msgSend, append([]uintptr{obj, sel}, ints...), r.X, r.Y, r.W, r.H)
	return ret
}

// getRect sends a message that answers with a rectangle.
func getRect(obj, sel uintptr) Rect {
	_, f := CallF(msgSend, []uintptr{obj, sel})
	return Rect{f[0], f[1], f[2], f[3]}
}
