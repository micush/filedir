package window

import (
	"os"
	"path/filepath"
)

// fontDirs are where Windows keeps fonts, its own and the ones a person added.
func fontDirs() []string {
	win := os.Getenv("WINDIR")
	if win == "" {
		win = `C:\Windows`
	}
	dirs := []string{filepath.Join(win, "Fonts")}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "Microsoft", "Windows", "Fonts"))
	}
	return dirs
}
