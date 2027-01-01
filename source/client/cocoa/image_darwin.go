package cocoa

import "runtime"

// Image makes a CGImage of w by h pixels, four bytes each: red, green, blue, and alpha already multiplied in.  The
// caller releases it with ReleaseImage.
func Image(pix []byte, w, h int) ID {
	if w <= 0 || h <= 0 || len(pix) < w*h*4 {
		return 0
	}
	data := Call(Sym("CFDataCreate"), 0, Ptr(&pix[0]), uintptr(w*h*4)) // a copy: the caller may draw on
	runtime.KeepAlive(pix)
	defer Call(Sym("CFRelease"), data)
	provider := Call(Sym("CGDataProviderCreateWithCFData"), data)
	defer Call(Sym("CGDataProviderRelease"), provider)
	space := Call(Sym("CGColorSpaceCreateDeviceRGB"))
	defer Call(Sym("CGColorSpaceRelease"), space)
	const premultipliedLast = 1
	return Call(Sym("CGImageCreate"), uintptr(w), uintptr(h), 8, 32, uintptr(w*4), space, premultipliedLast, provider, 0, 0, 0)
}

// ReleaseImage gives an image back.
func ReleaseImage(img ID) {
	if img != 0 {
		Call(Sym("CGImageRelease"), img)
	}
}
