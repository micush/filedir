package window

import (
	"os"
	"path/filepath"
)

// fontDirs are where a desktop keeps its fonts.
func fontDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{"/usr/share/fonts", "/usr/local/share/fonts", filepath.Join(home, ".local/share/fonts"), filepath.Join(home, ".fonts")}
}
