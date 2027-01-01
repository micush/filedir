package main

import (
	"strconv"
	"syscall"
	"unsafe"
)

// systemName is the release of Windows.  RtlGetVersion tells it as it is; the usual call answers old programs with an
// old release.
func systemName() string {
	var v struct {
		size, major, minor, build, platform uint32
		pack                                [128]uint16
		packMajor, packMinor, suite         uint16
		product, reserved                   byte
	}
	v.size = uint32(unsafe.Sizeof(v))
	get := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
	if get.Find() != nil {
		return "Windows"
	}
	if r, _, _ := get.Call(uintptr(unsafe.Pointer(&v))); r != 0 {
		return "Windows"
	}
	name := "Windows Server"
	if v.product == 1 { // a workstation
		switch {
		case v.major == 10 && v.build >= 22000:
			name = "Windows 11"
		case v.major == 10:
			name = "Windows 10"
		case v.major == 6 && v.minor == 3:
			name = "Windows 8.1"
		case v.major == 6 && v.minor == 2:
			name = "Windows 8"
		case v.major == 6 && v.minor == 1:
			name = "Windows 7"
		default:
			name = "Windows"
		}
	}
	return name + " (" + strconv.Itoa(int(v.major)) + "." + strconv.Itoa(int(v.minor)) + ", build " + strconv.Itoa(int(v.build)) + ")"
}
