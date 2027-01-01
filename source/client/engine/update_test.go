package engine

import "testing"

func TestBuildNames(t *testing.T) {
	for _, c := range [][4]string{
		{"linux", "amd64", "go1.24", "FileDirectorSync-170-linux-amd64"},
		{"linux", "arm64", "go1.24", "FileDirectorSync-170-linux-arm64"},
		{"windows", "amd64", "go1.24", "FileDirectorSync-170-windows-amd64.exe"},
		{"windows", "arm64", "go1.24", "FileDirectorSync-170-windows-arm64.exe"},
		{"windows", "amd64", "go1.20.14", "FileDirectorSync-170-windows-legacy.exe"},
		{"windows", "386", "go1.20.14", "FileDirectorSync-170-windows-legacy-x86.exe"},
		{"darwin", "arm64", "go1.24", "FileDirectorSync-170-macos.zip"},
		{"darwin", "amd64", "go1.20.14", "FileDirectorSync-170-macos-legacy.zip"},
	} {
		kind := buildKind(c[0], c[1], c[2])
		if got := BuildName(170, kind); got != c[3] {
			t.Errorf("%v: %s", c, got)
		}
		if v, ok := buildVersion(c[3], kind); !ok || v != 170 {
			t.Errorf("%s is not read back", c[3])
		}
	}
	for _, n := range []string{"FileDirectorSync-170-macos-legacy.zip", "FileDirectorSync--1-macos.zip", "FileDirectorSync-0170-macos.zip", "FileDirectorSync.exe"} {
		if _, ok := buildVersion(n, "macos"); ok {
			t.Errorf("%s was taken", n)
		}
	}
}
