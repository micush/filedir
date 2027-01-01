//go:build linux || windows || darwin

package main

// item is one line of the menu.
type item struct {
	id      int32
	label   string
	sep     bool
	enabled bool
	check   int // 0: no box, 1: clear, 2: ticked
	run     func()
}
