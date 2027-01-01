// Package slices is the few parts of the standard library's slices package that the sync clients use.  The client
// for older versions of macOS is built with Go 1.20, which does not have it.
package slices

import "sort"

type ordered interface {
	~int | ~int32 | ~int64 | ~uint | ~uint32 | ~uint64 | ~float64 | ~string
}

// Clone is a copy of s.
func Clone[S ~[]E, E any](s S) S {
	if s == nil {
		return nil
	}
	return append(S([]E{}), s...)
}

// Index is where v is first in s; -1: nowhere.
func Index[S ~[]E, E comparable](s S, v E) int {
	for i := range s {
		if s[i] == v {
			return i
		}
	}
	return -1
}

// ContainsFunc reports whether f is true of anything in s.
func ContainsFunc[S ~[]E, E any](s S, f func(E) bool) bool {
	for _, v := range s {
		if f(v) {
			return true
		}
	}
	return false
}

// Equal reports whether a and b hold the same in the same order.
func Equal[S ~[]E, E comparable](a, b S) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Delete takes s[i:j] out of s.
func Delete[S ~[]E, E any](s S, i, j int) S { return append(s[:i], s[j:]...) }

// DeleteFunc takes out of s what f is true of.
func DeleteFunc[S ~[]E, E any](s S, f func(E) bool) S {
	out := s[:0]
	for _, v := range s {
		if !f(v) {
			out = append(out, v)
		}
	}
	return out
}

// Sort puts s in order.
func Sort[S ~[]E, E ordered](s S) { sort.Slice(s, func(i, j int) bool { return s[i] < s[j] }) }
