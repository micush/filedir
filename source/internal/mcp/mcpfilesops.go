package mcp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"filedir/filesync"
	"filedir/internal/files"
)

// The MCP tools that change the tree of a synced folder, besides files_write and files_upload_url: files_mkdir, files_delete, files_move
// and files_copy.  They are the Files page's own operations (fd_files_api.go) for a read-write caller.  Nothing is removed for good: a
// delete, and a file that a move or a copy replaces, goes to the folder's trash on the node that took the call (30 days by default).
// Settings, folders and users are still changed in the GUI only.

// mcpFolderOf is the synced folder a tool names, or an error that says what is wrong.
func mcpFolderOf(c *mcpCtx, key string) (*files.FdFolder, error) {
	if files.FdSvc == nil {
		return nil, errors.New("file sync is not running")
	}
	f := files.FdSvc.Get(c.str(key))
	if f == nil || f.F == nil {
		return nil, errors.New("no such folder on this node")
	}
	return f, nil
}

func mcpFilesMkdir(c *mcpCtx) (any, error) {
	f, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	p := c.str("path")
	if p == "" {
		return nil, errors.New("path is required")
	}
	if files.InClientsDir(p) {
		return nil, errors.New(files.ClientsOnly)
	}
	if err := f.F.Mkdir(p); err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	f.Rescan()
	files.FdAudit(c.s, "files: %s: made folder %s over MCP", f.Cfg.ID, p)
	return map[string]any{"folder": c.str("folder"), "path": p, "made": true}, nil
}

func mcpFilesDelete(c *mcpCtx) (any, error) {
	f, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	p := strings.Trim(path.Clean("/"+c.str("path")), "/")
	if p == "" {
		return nil, errors.New("path is required (the folder itself cannot be deleted)")
	}
	if files.InClientsDir(p) {
		return nil, errors.New(files.ClientsOnly)
	}
	if err := f.F.Delete(p); err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	f.Rescan()
	files.FdAudit(c.s, "files: %s: deleted %s over MCP (kept in the trash)", f.Cfg.ID, p)
	return map[string]any{"folder": c.str("folder"), "path": p, "deleted": true, "note": "kept in the folder's trash on the node that took the call"}, nil
}

// mcpFilesCopyMove copies or moves a file or a folder tree, inside a folder or to another one, as the Files page does without its
// background mode.  to_folder defaults to the same folder; the parent of "to" must exist (files_mkdir makes it); a name that is taken is
// refused, unless "unique" asks for a free one ("name copy.ext").
func mcpFilesCopyMove(c *mcpCtx, move bool) (any, error) {
	src, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	dst := src
	if tf := c.str("to_folder"); tf != "" && tf != c.str("folder") {
		if dst, err = mcpFolderOf(c, "to_folder"); err != nil {
			return nil, err
		}
	}
	unique, _ := c.flag("unique")
	from, to := strings.Trim(path.Clean("/"+c.str("path")), "/"), strings.Trim(path.Clean("/"+c.str("to")), "/")
	if from == "" || to == "" {
		return nil, errors.New("path and to are required, and neither can be the folder itself")
	}
	if src == dst && (strings.HasPrefix(to, from+"/") || (to == from && (move || !unique))) {
		return nil, errors.New("that cannot be put into itself")
	}
	if files.InClientsDir(to) || move && files.InClientsDir(from) {
		return nil, errors.New(files.ClientsOnly)
	}
	if _, err := src.F.Stat(from); err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	if p := path.Dir(to); p != "." {
		if st, err := dst.F.Stat(p); err != nil || !st.IsDir() {
			return nil, errors.New("the folder it goes into is not there (make it with files_mkdir)")
		}
	}
	if _, err := dst.F.Stat(to); err == nil {
		if !unique {
			return nil, errors.New("that name is already there (unique:true picks a free name)")
		}
		if to, err = files.FdFreeName(dst, to); err != nil {
			return nil, errors.New(files.FdErrText(err))
		}
	}
	if move && src == dst {
		err = src.F.Rename(from, to)
	} else {
		a, b := files.DavTarget{F: src, Id: src.Cfg.ID, Rel: from}, files.DavTarget{F: dst, Id: dst.Cfg.ID, Rel: to}
		if err = files.DavCopyTree(a, b, false); err == nil && move {
			err = src.F.Delete(from)
		}
	}
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	src.Rescan()
	dst.Rescan()
	what := map[bool]string{true: "moved", false: "copied"}[move]
	files.FdAudit(c.s, "files: %s: %s %s/%s to %s/%s over MCP", dst.Cfg.ID, what, src.Cfg.ID, from, dst.Cfg.ID, to)
	return map[string]any{"folder": src.Cfg.ID, "path": from, "to_folder": dst.Cfg.ID, "to": to, what: true}, nil
}

// The trash of a folder is kept by each node on its own (a delete goes to the trash of the node that took it), so these tools work on the
// trash of the node that answers the call.

func mcpFilesTrash(c *mcpCtx) (any, error) {
	f, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	b, n := f.F.TrashSize()
	items, total, err := f.F.TrashEntries(c.str("when"), c.str("path"), 1000)
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	if items == nil {
		items = []filesync.TrashEntry{}
	}
	return map[string]any{"folder": c.str("folder"), "bytes": b, "files": n, "entries": items, "total": total, "truncated": total > len(items),
		"note": "this is the trash of the node that answered; each node keeps its own"}, nil
}

func mcpFilesTrashEmpty(c *mcpCtx) (any, error) {
	f, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	if ok, _ := c.flag("confirm"); !ok {
		return nil, errors.New("this removes what is in the trash for good, on the node that answers; ask again with confirm: true to do it")
	}
	b, n, err := f.F.EmptyTrash()
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	files.FdAudit(c.s, "files: %s: emptied the trash over MCP (%d files, %d bytes)", f.Cfg.ID, n, b)
	return map[string]any{"folder": c.str("folder"), "bytes": b, "files": n, "emptied": true}, nil
}

func mcpFilesTrashRestore(c *mcpCtx) (any, error) {
	f, err := mcpFolderOf(c, "folder")
	if err != nil {
		return nil, err
	}
	when, name := c.str("when"), c.str("name")
	if when == "" || name == "" {
		return nil, errors.New("when and name are required (as files_trash lists them)")
	}
	if files.InClientsDir(name) {
		return nil, errors.New(files.ClientsOnly)
	}
	n, err := f.F.RestoreTrash(when, name)
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	f.Rescan()
	files.FdAudit(c.s, "files: %s: restored %s from the trash over MCP (%d files)", f.Cfg.ID, name, n)
	return map[string]any{"folder": c.str("folder"), "name": name, "files": n, "restored": true}, nil
}

func mcpFilesRead(c *mcpCtx) (any, error) {
	if files.FdSvc == nil {
		return nil, errors.New("file sync is not running")
	}
	folder, p := c.str("folder"), c.str("path")
	f := files.FdSvc.Get(folder)
	if f == nil || f.F == nil {
		return nil, errors.New("no such folder on this node")
	}
	fh, st, err := f.F.OpenRead(p)
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	defer fh.Close()
	size := st.Size()
	off := int64(c.num("offset", 0))
	if off < 0 || off > size {
		return nil, errors.New("offset is beyond the end of the file")
	}
	max := int64(c.w.Status.Sup().McpResultLimit()/2) - 4096 // base64 and the JSON around it must fit the result limit
	n := int64(files.McpFileChunk)
	if l := int64(c.num("length", 0)); l > 0 {
		n = l
	}
	n = min(n, max, size-off)
	buf := make([]byte, n)
	if got, err := fh.ReadAt(buf, off); err != nil && !(err == io.EOF && int64(got) == n) {
		return nil, errors.New("the file could not be read")
	}
	enc := c.str("encoding")
	if enc != "text" && enc != "base64" { // auto: text only when this is all of a text file
		enc = "base64"
		if off == 0 && n == size && utf8.Valid(buf) && bytes.IndexByte(buf, 0) < 0 {
			enc = "text"
		}
	}
	out := map[string]any{"folder": folder, "path": p, "size": size, "mod": st.ModTime().Unix(), "offset": off, "length": n, "eof": off+n >= size, "encoding": enc}
	if enc == "text" {
		if !utf8.Valid(buf) {
			return nil, errors.New("this part of the file is not valid UTF-8 text: use encoding base64")
		}
		out["content"] = string(buf)
	} else {
		out["content"] = base64.StdEncoding.EncodeToString(buf)
	}
	return out, nil
}

func mcpFilesWrite(c *mcpCtx) (any, error) {
	if files.FdSvc == nil {
		return nil, errors.New("file sync is not running")
	}
	folder, p := c.str("folder"), c.str("path")
	f := files.FdSvc.Get(folder)
	if f == nil || f.F == nil {
		return nil, errors.New("no such folder on this node")
	}
	content, _ := c.args["content"].(string) // as given: not trimmed
	var data []byte
	if c.str("encoding") == "base64" {
		b, err := base64.StdEncoding.DecodeString(strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' {
				return -1
			}
			return r
		}, content))
		if err != nil {
			return nil, errors.New("content is not valid base64")
		}
		data = b
	} else {
		data = []byte(content)
	}
	if files.InClientsDir(p) {
		return nil, errors.New(files.ClientsOnly)
	}
	off := int64(c.num("offset", 0))
	more, _ := c.flag("more")
	if off < 0 {
		return nil, errors.New("offset cannot be negative")
	}
	var size int64
	var err error
	if off == 0 && !more {
		size, err = f.F.WriteFile(p, bytes.NewReader(data))
	} else {
		if size, err = f.F.StageAppend(p, off, data); err == nil && !more {
			size, err = f.F.StageCommit(p)
		}
	}
	if err != nil {
		return nil, errors.New(files.FdErrText(err))
	}
	if !more {
		f.Rescan()
		files.FdAudit(c.s, "files: %s: wrote %s (%d bytes) over MCP", f.Cfg.ID, p, size)
	}
	return map[string]any{"folder": folder, "path": p, "size": size, "complete": !more}, nil
}

func filesMCPTools() []mcpTool {
	return []mcpTool{
		{name: "files_read", title: "Read a file",
			desc:   "Download a file of a synced folder. The answer has size, mod (unix seconds), offset, length, eof, encoding and content. A text file that fits in one answer comes back as text; anything else as base64 (encoding \"base64\"), in parts: ask again with offset set to offset+length until eof is true. length is at most about half the result limit; the default is 512 KB. Where the privacy level hides things (addresses, e-mail addresses), they are hidden in text content too: use encoding base64 to get the bytes exactly.",
			noNode: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The file's path inside it, no leading slash (see files_list).", required: true},
				{name: "offset", typ: "integer", desc: "Where to start, in bytes. Default 0."},
				{name: "length", typ: "integer", desc: "How many bytes at most. Default 512 KB."},
				{name: "encoding", typ: "string", enum: []string{"auto", "text", "base64"}, desc: "auto (default): text for a whole text file, else base64."},
			},
			run: mcpFilesRead},
		{name: "files_download_url", title: "Link to download a file",
			desc:   "Make a short-lived link that downloads one file of a synced folder with a plain HTTP GET, so a large file does not have to pass through this conversation as base64 text. Run curl on the link from a machine that can reach the gateway address. The answer has url, expires (unix seconds) and how. The link opens only that file and stops working after the given minutes (default 15, at most 1440).",
			noNode: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The file's path inside it, no leading slash (see files_list).", required: true},
				{name: "minutes", typ: "integer", desc: "How long the link works. Default 15, at most 1440."},
			},
			run: func(c *mcpCtx) (any, error) { return mcpFilesLink(c, false) }},
		{name: "files_upload_url", title: "Link to upload a file",
			desc:   "Make a short-lived link that uploads one file into a synced folder with a plain HTTP PUT, so a large file does not have to pass through this conversation as base64 text. Run curl -T LOCALFILE on the link from a machine that can reach the gateway address; the folders on the way are made and a file that is there is replaced (the old one goes to the folder's trash for 30 days). The answer has url, expires (unix seconds) and how. The link writes only that path and stops working after the given minutes (default 15, at most 1440). Treat the link as a password until then.",
			noNode: true, write: true, destructive: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The file's path inside it, no leading slash.", required: true},
				{name: "minutes", typ: "integer", desc: "How long the link works. Default 15, at most 1440."},
			},
			run: func(c *mcpCtx) (any, error) { return mcpFilesLink(c, true) }},
		{name: "files_write", title: "Write a file",
			desc:   "Upload a file into a synced folder, making the folders on the way. A file that is there is replaced (the old one goes to the folder's trash for 30 days); the other nodes get it within seconds. One call carries up to about 700 KB of data (the request is limited to 1 MB). For a larger file send it in parts: the first with offset 0 and more true, each next with offset set to the bytes sent so far and more true, the last with more false; nothing appears in the folder until the last part arrives. content is text, or base64 with encoding base64 (use it for anything that is not plain text).",
			noNode: true, write: true, destructive: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The file's path inside it, no leading slash.", required: true},
				{name: "content", typ: "string", desc: "The file's contents (or this part of them).", required: true},
				{name: "encoding", typ: "string", enum: []string{"text", "base64"}, desc: "text (default) or base64."},
				{name: "offset", typ: "integer", desc: "For a file sent in parts: the bytes sent so far. Default 0."},
				{name: "more", typ: "boolean", desc: "True when more parts follow. Default false."},
			},
			run: mcpFilesWrite},
		{name: "files_mkdir", title: "Make a folder",
			desc:   "Make a folder inside a synced folder (the folders on the way too). Nothing happens if it is already there.",
			noNode: true, write: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The new folder's path inside it, no leading slash.", required: true},
			},
			run: mcpFilesMkdir},
		{name: "files_delete", title: "Delete a file or folder",
			desc:   "Delete a file, or a folder with everything in it. It is not gone for good: it goes to the synced folder's trash on the node that answers (30 days by default) and the other nodes drop it within seconds.",
			noNode: true, write: true, destructive: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "The file's or folder's path inside it, no leading slash.", required: true},
			},
			run: mcpFilesDelete},
		{name: "files_move", title: "Move or rename a file or folder",
			desc:   "Move or rename a file or a folder tree, inside a synced folder or into another one (to_folder). The folder it goes into must exist (files_mkdir) and the name must be free, unless unique is true, which picks a free name (\"name copy.ext\").",
			noNode: true, write: true, destructive: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder it is in (see files_status).", required: true},
				{name: "path", typ: "string", desc: "What to move, inside it.", required: true},
				{name: "to", typ: "string", desc: "Where it goes: the whole new path, including its name.", required: true},
				{name: "to_folder", typ: "string", desc: "Another synced folder to move it into. Default: the same one."},
				{name: "unique", typ: "boolean", desc: "Pick a free name when the new one is taken. Default false."},
			},
			run: func(c *mcpCtx) (any, error) { return mcpFilesCopyMove(c, true) }},
		{name: "files_copy", title: "Copy a file or folder",
			desc:   "Copy a file or a folder tree, inside a synced folder or into another one (to_folder). The folder it goes into must exist (files_mkdir) and the name must be free, unless unique is true, which picks a free name (\"name copy.ext\").",
			noNode: true, write: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder it is in (see files_status).", required: true},
				{name: "path", typ: "string", desc: "What to copy, inside it.", required: true},
				{name: "to", typ: "string", desc: "Where the copy goes: the whole new path, including its name.", required: true},
				{name: "to_folder", typ: "string", desc: "Another synced folder to copy it into. Default: the same one."},
				{name: "unique", typ: "boolean", desc: "Pick a free name when the new one is taken. Default false."},
			},
			run: func(c *mcpCtx) (any, error) { return mcpFilesCopyMove(c, false) }},
		{name: "files_trash", title: "List the trash",
			desc:   "What the trash of a synced folder holds on the node that answers (each node keeps its own): the size, and one level of entries. Without when the answer lists the deletions by time; give when (and path to go into a folder) to list what is in one.",
			noNode: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder's name (see files_status).", required: true},
				{name: "when", typ: "string", desc: "A deletion's time, as the listing gave it."},
				{name: "path", typ: "string", desc: "A folder inside that deletion."},
			},
			run: mcpFilesTrash},
		{name: "files_trash_restore", title: "Restore from the trash",
			desc:   "Put a file or folder of the trash back where it was deleted from. when and name are as files_trash lists them.",
			noNode: true, write: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder's name.", required: true},
				{name: "when", typ: "string", desc: "The deletion's time, from files_trash.", required: true},
				{name: "name", typ: "string", desc: "The entry's name, from files_trash.", required: true},
			},
			run: mcpFilesTrashRestore},
		{name: "files_trash_empty", title: "Empty the trash",
			desc:   "Remove everything in a synced folder's trash FOR GOOD on the node that answers; it cannot be got back. Each node keeps its own trash. Needs confirm: true.",
			noNode: true, write: true, destructive: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The synced folder's name.", required: true},
				{name: "confirm", typ: "boolean", desc: "Must be true.", required: true},
			},
			run: mcpFilesTrashEmpty},
		{name: "files_status", title: "File sync status",
			desc:   "The state of file sync on every node: each folder's path, how many files, folders, links and bytes it holds, how many deletions are remembered, how many conflict copies exist, when it was last scanned, any error, and when and how much it last synced with each other node.",
			noNode: true,
			run: func(c *mcpCtx) (any, error) {
				b, err := c.get("/api/files/status")
				return asAny(b), err
			}},
		{name: "files_list", title: "List files",
			desc:   "The files and folders directly under a path of a synced folder, from the node that answers (every node holds the same files once synced; files_status shows whether they are caught up). Folders first, then by name. Each entry has name, path, kind (file, dir, link), size, modification time (unix seconds), the node that last changed it, and whether it is a conflict copy.",
			noNode: true,
			props: []mcpProp{
				{name: "folder", typ: "string", desc: "The folder's name (see files_status).", required: true},
				{name: "path", typ: "string", desc: "A path inside it, no leading slash. Absent: the top."},
				{name: "limit", typ: "integer", desc: "How many entries, default 1000, at most 5000."},
			},
			run: func(c *mcpCtx) (any, error) {
				v := url.Values{}
				for _, k := range []string{"folder", "path", "limit"} {
					if s := c.str(k); s != "" {
						v.Set(k, s)
					}
				}
				b, err := c.get("/api/files/list?" + v.Encode())
				return asAny(b), err
			}},
	}
}

// mcpFilesLink makes the link for files_download_url (upload false) or files_upload_url (upload true).
func mcpFilesLink(c *mcpCtx, upload bool) (any, error) {
	if files.FdSvc == nil {
		return nil, errors.New("file sync is not running")
	}
	folder, p := c.str("folder"), c.str("path")
	f := files.FdSvc.Get(folder)
	if f == nil || f.F == nil {
		return nil, errors.New("no such folder on this node")
	}
	if p == "" {
		return nil, errors.New("path is required")
	}
	mins := c.num("minutes", files.LinkDefMinutes)
	if mins < 1 || mins > files.LinkMaxMinutes {
		return nil, errors.New("minutes is 1 to 1440")
	}
	host, _ := c.ctx.Value(files.McpHostKey{}).(string)
	if host == "" {
		return nil, errors.New("cannot tell which address this call came to")
	}
	exp := time.Now().Add(time.Duration(mins) * time.Minute)
	l := files.PubLink{Folder: folder, Path: p, Exp: exp.Unix()}
	var key []byte
	var prefix string
	if upload {
		key, prefix = c.w.LinkKey(files.PubUpContext), "/up/"
	} else {
		fh, _, err := f.F.OpenRead(p)
		if err != nil {
			return nil, errors.New(files.FdErrText(err))
		}
		fh.Close()
		key, prefix = c.w.PubLinkKey(), "/dl/"
	}
	if key == nil {
		return nil, errors.New("no key to sign a link with on this node")
	}
	u := "https://" + host + prefix + files.PubLinkSign(key, l) + "/" + url.PathEscape(path.Base(p))
	files.FdAudit(c.s, "files: %s: made a %s link for %s, valid %d minute(s)", f.Cfg.ID, map[bool]string{true: "upload", false: "download"}[upload], p, mins)
	out := map[string]any{"folder": folder, "path": p, "url": u, "expires": exp.Unix(), "minutes": mins}
	if upload {
		out["how"] = "Send the file's bytes as the body of a PUT (or POST) to url, from a machine that can reach this address, for example: curl -T LOCALFILE URL. The answer is JSON with the size. The link writes this one file, replacing what is there, and stops working at expires."
	} else {
		out["how"] = "GET url from a machine that can reach this address, for example: curl -o LOCALFILE URL. The link opens this one file and stops working at expires."
	}
	return out, nil
}
