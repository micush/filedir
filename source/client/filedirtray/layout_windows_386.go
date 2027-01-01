package main

import "unsafe"

// Windows reads these structures as they lie in memory.  On 32-bit builds each must have the documented size, or the
// build fails here.
var (
	_ = [1]int{}[unsafe.Sizeof(notifyData{})-956]
	_ = [1]int{}[unsafe.Sizeof(credential{})-52]
)
