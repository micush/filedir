package main

import "syscall"

// systemName is the release of macOS.
func systemName() string {
	v, err := syscall.Sysctl("kern.osproductversion")
	if err != nil || v == "" { // before 10.13.4
		return "macOS"
	}
	return "macOS " + v
}
