//go:build linux || windows || darwin

package window

// Key is a key that was pressed: a character, or one of the named keys.
type Key struct {
	Rune  rune
	Name  string
	Shift bool
	Ctrl  bool
}
