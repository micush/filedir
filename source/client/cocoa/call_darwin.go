package cocoa

import (
	"math"
	"runtime"
	"unsafe"
)

//go:cgo_import_dynamic libc_dlopen dlopen "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_dlsym dlsym "/usr/lib/libSystem.B.dylib"

var (
	dlopenAddr    uintptr // the addresses of the assembly in the .s files
	dlsymAddr     uintptr
	callFrameAddr uintptr
)

// syscall is the runtime's way of calling a C function with three arguments on the system stack.  Borrowing it is
// how this program calls C at all; golang.org/x/sys does the same.
//
//go:linkname syscall_syscall syscall.syscall
func syscall_syscall(fn, a1, a2, a3 uintptr) (r1, r2, err uintptr)

// frame is a call written down for callFrame; the assembly knows the offsets.
type frame struct {
	fn    uintptr
	x     [8]uintptr // integer and pointer arguments
	f     [8]uint64  // floating point arguments
	stack [8]uintptr // what did not fit in registers
	ret   [2]uintptr
	fret  [4]uint64
}

var keep any

// Ptr is p as an argument.  What it points at is moved to the heap, so that it does not move during the call.
//
//go:noinline
func Ptr[T any](p *T) uintptr {
	if callFrameAddr == 1 { // never: it only makes p escape
		keep = p
	}
	return uintptr(unsafe.Pointer(p))
}

func (f *frame) call() {
	syscall_syscall(callFrameAddr, Ptr(f), 0, 0)
	runtime.KeepAlive(f)
}

func newFrame(fn uintptr, ints []uintptr) *frame {
	f := &frame{fn: fn}
	n := copy(f.x[:intRegisters], ints)
	copy(f.stack[:], ints[n:])
	return f
}

// Call calls a C function with integer and pointer arguments.
func Call(fn uintptr, args ...uintptr) uintptr {
	if fn == 0 {
		return 0
	}
	f := newFrame(fn, args)
	f.call()
	return f.ret[0]
}

// CallF calls a C function with integer arguments and then floating point ones, and returns what came back in both
// kinds of register.
func CallF(fn uintptr, ints []uintptr, floats ...float64) (uintptr, [4]float64) {
	var out [4]float64
	if fn == 0 {
		return 0, out
	}
	f := newFrame(fn, ints)
	for i, v := range floats {
		f.f[i] = math.Float64bits(v)
	}
	f.call()
	for i := 0; i < 4; i++ {
		out[i] = math.Float64frombits(f.fret[i])
	}
	return f.ret[0], out
}

func cstring(s string) *byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return &b[0]
}

func dlopen(path string) {
	p := cstring(path)
	syscall_syscall(dlopenAddr, Ptr(p), 2 /* RTLD_NOW */, 0)
	runtime.KeepAlive(p)
}

// Sym is the address of a function or variable in the libraries that are loaded; 0: there is none.
func Sym(name string) uintptr {
	p := cstring(name)
	r, _, _ := syscall_syscall(dlsymAddr, ^uintptr(1) /* RTLD_DEFAULT */, Ptr(p), 0)
	runtime.KeepAlive(p)
	return r
}
