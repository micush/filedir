package core

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// FilesConfig is the set of synced folders.  It is part of the shared settings, so a folder added on one node is on all of them.
type FilesConfig struct {
	Folders []FolderCfg `json:"folders,omitempty"`
	// MaxDiskPct: nothing is written or fetched into a folder that would take its disk past this percent full, so the files cannot fill the
	// host.  0 is the default, 80; 100 turns the limit off.
	MaxDiskPct int `json:"max_disk_pct,omitempty"`
	// Bandwidth limits in Mbit/s, per node, shared by all the transfers of the kind on it (0: none): what people upload, what is downloaded
	// from this node, and what this node sends to the other nodes to replicate.
	LimitUploadMbit   int `json:"limit_upload_mbit,omitempty"`
	LimitDownloadMbit int `json:"limit_download_mbit,omitempty"`
	LimitReplMbit     int `json:"limit_repl_mbit,omitempty"`
	// Private folders: the size limit in GB (0: 10), and the limits of those who have their own, by folder key.
	PrivateGB     int            `json:"private_gb,omitempty"`
	PrivateOff    bool           `json:"private_off,omitempty"` // private folders are switched off (they are on unless set)
	PrivateDir    string         `json:"private_dir,omitempty"` // where they are kept; "": beside the root folder
	PrivateLimits map[string]int `json:"private_limits,omitempty"`
	// PrivateDeleted is when each deleted private folder was deleted: a node removes what it has from before then.
	PrivateDeleted map[string]int64 `json:"private_deleted,omitempty"`
	// PrivateIgnore is what private folders leave out, as a public folder's Ignore: under "" for all of them, under a
	// folder's name for one that has its own.
	PrivateIgnore map[string][]string `json:"private_ignore,omitempty"`
}

const fdMaxLimitMbit = 100000

const fdDefaultDiskPct = 80

// diskPct is the limit in force: the default when none is set, and 0 (none) when it is 100.
func (f FilesConfig) DiskPct() int {
	switch {
	case f.MaxDiskPct <= 0:
		return fdDefaultDiskPct
	case f.MaxDiskPct >= 100:
		return 0
	}
	return f.MaxDiskPct
}

// FolderCfg is one synced folder.  The path is the same on every node.
type FolderCfg struct {
	ID          string   `json:"id"`                     // the name every node knows it by
	Path        string   `json:"path"`                   // where it lives on each node
	Ignore      []string `json:"ignore,omitempty"`       // patterns left out of the sync
	IgnorePerms bool     `json:"ignore_perms,omitempty"` // do not sync permission bits
	MaxFileMB   int      `json:"max_file_mb,omitempty"`  // larger files are left alone (0: no limit)
	TrashDays   int      `json:"trash_days,omitempty"`   // 0: 30
	Paused      bool     `json:"paused,omitempty"`
}

// PrivateIgnoreFor is what one private folder leaves out: its own patterns if it has any, and the default otherwise.
func (f FilesConfig) PrivateIgnoreFor(key string) []string {
	if own := f.PrivateIgnore[key]; len(own) > 0 {
		return own
	}
	return f.PrivateIgnore[""]
}

// fdRootID is the name of the root folder: the one that the Files page shows first, with every other synced folder listed inside it
// (wherever each is kept on the disk).  At most one, as every name is unique.
const FdRootID = "/"

var FolderIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (f *FilesConfig) clone() *FilesConfig {
	if f == nil {
		return nil
	}
	c := &FilesConfig{MaxDiskPct: f.MaxDiskPct, LimitUploadMbit: f.LimitUploadMbit, LimitDownloadMbit: f.LimitDownloadMbit, LimitReplMbit: f.LimitReplMbit, PrivateGB: f.PrivateGB, PrivateOff: f.PrivateOff, PrivateDir: f.PrivateDir}
	for k, v := range f.PrivateLimits {
		if c.PrivateLimits == nil {
			c.PrivateLimits = map[string]int{}
		}
		c.PrivateLimits[k] = v
	}
	for k, v := range f.PrivateDeleted {
		if c.PrivateDeleted == nil {
			c.PrivateDeleted = map[string]int64{}
		}
		c.PrivateDeleted[k] = v
	}
	for k, v := range f.PrivateIgnore {
		if c.PrivateIgnore == nil {
			c.PrivateIgnore = map[string][]string{}
		}
		c.PrivateIgnore[k] = append([]string(nil), v...)
	}
	for _, fc := range f.Folders {
		fc.Ignore = append([]string(nil), fc.Ignore...)
		if len(fc.Ignore) == 0 {
			fc.Ignore = nil
		}
		c.Folders = append(c.Folders, fc)
	}
	if len(c.Folders) == 0 && c.MaxDiskPct == 0 && c.LimitUploadMbit == 0 && c.LimitDownloadMbit == 0 && c.LimitReplMbit == 0 && c.PrivateGB == 0 && !c.PrivateOff && c.PrivateDir == "" && c.PrivateLimits == nil && c.PrivateDeleted == nil && c.PrivateIgnore == nil {
		return nil
	}
	return c
}

// Validate checks the folders.  A nil or empty set is fine: the node then syncs nothing.
func (f *FilesConfig) Validate() error {
	if f == nil {
		return nil
	}
	if f.MaxDiskPct < 0 || (f.MaxDiskPct > 0 && f.MaxDiskPct < 10) || f.MaxDiskPct > 100 {
		return fmt.Errorf("files: the disk limit must be from 10 to 100 percent (100: no limit)")
	}
	for name, v := range f.PrivateIgnore {
		if len(v) > 200 {
			return fmt.Errorf("files: private folders %s: at most 200 ignore patterns", name)
		}
	}
	for _, v := range []int{f.LimitUploadMbit, f.LimitDownloadMbit, f.LimitReplMbit} {
		if v < 0 || v > fdMaxLimitMbit {
			return fmt.Errorf("files: a bandwidth limit is from 1 to %d Mbit/s (0: none)", fdMaxLimitMbit)
		}
	}
	if f.PrivateGB < 0 || f.PrivateGB > PrivateMaxGB || len(f.PrivateLimits) > 100000 {
		return fmt.Errorf("files: a private folder limit is from 1 to %d GB", PrivateMaxGB)
	}
	if d := f.PrivateDir; d != "" {
		if !filepath.IsAbs(d) || filepath.Clean(d) == string(filepath.Separator) {
			return fmt.Errorf("files: the base folder of the private folders is a full path, such as /srv/private")
		}
		f.PrivateDir = filepath.Clean(d)
		for _, fc := range f.Folders {
			if a, b := filepath.Clean(fc.Path)+"/", f.PrivateDir+"/"; strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return fmt.Errorf("files: the private folders cannot be inside the folder %s, or around it", fc.ID)
			}
		}
	}
	for _, v := range f.PrivateLimits {
		if v < 1 || v > PrivateMaxGB {
			return fmt.Errorf("files: a private folder limit is from 1 to %d GB", PrivateMaxGB)
		}
	}
	for i := range f.Folders { // a synced folder of that name would take the place of people's own
		if strings.EqualFold(f.Folders[i].ID, PrivateName) {
			f.Folders[i].ID = PrivateMoved
		}
	}
	ids, paths := map[string]bool{}, []string{}
	for i, fc := range f.Folders {
		if fc.ID != FdRootID && !FolderIDRe.MatchString(fc.ID) {
			return fmt.Errorf("files: folder %d: the name %q must be letters, digits, . _ - (at most 64), or / for the root", i+1, fc.ID)
		}
		if ids[fc.ID] {
			return fmt.Errorf("files: the name %q is used twice", fc.ID)
		}
		ids[fc.ID] = true
		if strings.ContainsRune(fc.Path, 0) || !filepath.IsAbs(fc.Path) || filepath.Clean(fc.Path) == "/" {
			return fmt.Errorf("files: %s: the path %q must be an absolute path to a folder (not /)", fc.ID, fc.Path)
		}
		fc.Path = filepath.Clean(fc.Path)
		for _, p := range paths {
			if p == fc.Path || strings.HasPrefix(p+"/", fc.Path+"/") || strings.HasPrefix(fc.Path+"/", p+"/") {
				return fmt.Errorf("files: %s: the path %q overlaps another folder", fc.ID, fc.Path)
			}
		}
		paths = append(paths, fc.Path)
		if fc.MaxFileMB < 0 || fc.TrashDays < 0 || fc.TrashDays > 3650 {
			return fmt.Errorf("files: %s: a limit is out of range", fc.ID)
		}
		if len(fc.Ignore) > 200 {
			return fmt.Errorf("files: %s: at most 200 ignore patterns", fc.ID)
		}
	}
	return nil
}
