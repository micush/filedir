package cocoa

import (
	"runtime"
	"strings"
	"sync"
	"unsafe"
)

// ID is an object, a class or a selector of the Objective-C runtime.
type ID = uintptr

var (
	msgSend, msgSendStret, getClass, registerName, poolPush, poolPop, isMain ID
	selectors                                                                sync.Map
)

func init() {
	// what every part of the app needs, loaded before anything asks for a class
	for _, f := range []string{"Foundation", "AppKit", "CoreGraphics", "QuartzCore", "CoreFoundation", "Security"} {
		dlopen("/System/Library/Frameworks/" + f + ".framework/" + f)
	}
	msgSend, msgSendStret = Sym("objc_msgSend"), Sym("objc_msgSend_stret")
	getClass, registerName = Sym("objc_getClass"), Sym("sel_registerName")
	poolPush, poolPop = Sym("objc_autoreleasePoolPush"), Sym("objc_autoreleasePoolPop")
}

// Class is the class of that name; 0: this system has none.
func Class(name string) ID {
	p := cstring(name)
	r := Call(getClass, Ptr(p))
	runtime.KeepAlive(p)
	return r
}

// Sel is the selector of that name.
func Sel(name string) ID {
	if v, ok := selectors.Load(name); ok {
		return v.(ID)
	}
	p := cstring(name)
	r := Call(registerName, Ptr(p))
	runtime.KeepAlive(p)
	selectors.Store(name, r)
	return r
}

// Msg sends a message with integer, pointer and object arguments.  A message to no object does nothing.
func Msg(obj ID, sel string, args ...uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	return Call(msgSend, append([]uintptr{obj, Sel(sel)}, args...)...)
}

// MsgF sends a message whose arguments include floating point ones, which follow the others.
func MsgF(obj ID, sel string, ints []uintptr, floats ...float64) (uintptr, [4]float64) {
	if obj == 0 {
		return 0, [4]float64{}
	}
	return CallF(msgSend, append([]uintptr{obj, Sel(sel)}, ints...), floats...)
}

// MsgBool is for a message that answers yes or no: only the lowest byte of the answer means anything.
func MsgBool(obj ID, sel string, args ...uintptr) bool { return Msg(obj, sel, args...)&0xff != 0 }

// MsgFloat is for a message that answers with one floating point number.
func MsgFloat(obj ID, sel string) float64 {
	_, f := MsgF(obj, sel, nil)
	return f[0]
}

// MsgRect sends a message that takes a rectangle after its other arguments.
func MsgRect(obj ID, sel string, r Rect, args ...uintptr) uintptr {
	if obj == 0 {
		return 0
	}
	return msgRect(obj, Sel(sel), r, args...)
}

// GetRect sends a message that answers with a rectangle.
func GetRect(obj ID, sel string) Rect {
	if obj == 0 {
		return Rect{}
	}
	return getRect(obj, Sel(sel))
}

// New is a new object of a class, which the caller releases.
func New(class string) ID { return Msg(Msg(Class(class), "alloc"), "init") }

// String is s as an NSString, which lasts until the pool it was made in is emptied.
func String(s string) ID {
	p := cstring(strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", " "), "?"))
	r := Msg(Class("NSString"), "stringWithUTF8String:", Ptr(p))
	runtime.KeepAlive(p)
	return r
}

// GoString is an NSString as a Go string.
func GoString(s ID) string {
	p := Msg(s, "UTF8String")
	if p == 0 {
		return ""
	}
	n := Call(Sym("strlen"), p)
	b := make([]byte, n)
	if n > 0 {
		Call(Sym("memcpy"), Ptr(&b[0]), p, n)
	}
	return string(b)
}

// Pool runs fn inside an autorelease pool of its own.  It must not move between threads: the caller is locked to one.
func Pool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := Call(poolPush)
	defer Call(poolPop, p)
	fn()
}

// Deref is what the pointer-sized variable at an address holds, as for the constants the libraries export.
func Deref(addr uintptr) uintptr {
	if addr == 0 {
		return 0
	}
	var v uintptr
	Call(Sym("memcpy"), Ptr(&v), addr, unsafe.Sizeof(v))
	return v
}
