package window

// The client for older versions of macOS is built with Go 1.20, which has no min or max of its own.

func min[T ~int | ~uint8 | ~int32 | ~int64 | ~float64](a, b T) T {
	if b < a {
		return b
	}
	return a
}

func max[T ~int | ~uint8 | ~int32 | ~int64 | ~float64](a, b T) T {
	if b > a {
		return b
	}
	return a
}
