package window

import (
	"os"
	"path/filepath"
)

// fontDirs are where macOS keeps fonts.  Arial is in one of the first two, on old systems and new.
func fontDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{"/Library/Fonts", "/System/Library/Fonts", filepath.Join(home, "Library", "Fonts")}
}
