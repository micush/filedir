"use strict";
// FileDirector web GUI: the files page.

// A big file goes up in pieces that can be taken up again: when the connection drops, it asks the server how much is there and sends the
// rest, waiting a little longer each time (up to 15 s), for about ten minutes in all.  A small file is sent again whole.
const UPLOAD_PIECE = 8 << 20, UPLOAD_RESUME_MIN = 4 << 20, UPLOAD_QUIET = 120000;   // a request that has not finished in two minutes is made again
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const transient = (e) => e.message !== "unauthenticated" && (!e.status || (e.status >= 500 && e.status !== 507 && e.status !== 501) || e.status === 408 || e.status === 429);   // no status: the network; a full disk is not going to pass
// a signal that stops a request that has gone quiet: it fires when the person's own signal does, or after ms
function withTimeout(signal, ms) {
  const c = new AbortController(), t = setTimeout(() => c.abort(), ms), on = () => c.abort();
  if (signal) { if (signal.aborted) c.abort(); else signal.addEventListener("abort", on); }
  return { signal: c.signal, done: () => { clearTimeout(t); if (signal) signal.removeEventListener("abort", on); } };
}
async function apiUploadResumable(fo, path, file, onProgress, onWait, signal) {
  let id = null, off = 0, tries = 0;
  for (;;) {
    try {
      if (!id) { const d = (await api("POST", "/api/files/upload/begin", { folder: fo, path, size: file.size })).data; if (d.skipped) return d; id = d.id; off = d.offset; }
      while (off < file.size) {
        const wt = withTimeout(signal, UPLOAD_QUIET);
        let res, data = null;
        try {
          res = await fetch(route("/api/files/upload/chunk?id=" + id + "&offset=" + off), {
            method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/octet-stream", "X-CSRF-Token": state.session.csrf },
            body: file.slice(off, Math.min(off + UPLOAD_PIECE, file.size)), signal: wt.signal,
          });
          try { data = await res.json(); } catch (_) { /* not JSON */ }
        } finally { wt.done(); }
        if (res.status === 401) { stopAllTimers(); state.session = null; showLogin(); throw new Error("unauthenticated"); }
        if (res.status === 409 && data && typeof data.offset === "number") { off = data.offset; continue; }   // it is somewhere else: go there
        if (res.status === 404) { id = null; throw Object.assign(new Error("the upload was lost"), { status: 503 }); }   // another node or a restart: again from the start
        if (!res.ok) throw Object.assign(new Error((data && data.error) || res.statusText || "upload failed"), { status: res.status });
        off = data.data.offset; tries = 0; onProgress(off, file.size);
      }
      try { return (await api("POST", "/api/files/upload/finish", { id })).data; }
      catch (e) {
        if (e.status === 409 && e.data && typeof e.data.offset === "number") { off = e.data.offset; continue; }
        if (e.status === 404) { id = null; throw Object.assign(new Error("the upload was lost"), { status: 503 }); }
        throw e;
      }
    } catch (e) {
      if (signal && signal.aborted) throw e;   // cancelled: no second try
      if (!transient(e) || ++tries > 45) throw e;
      const wait = Math.min(1000 * 2 ** (tries - 1), 15000);
      onWait(wait, e);
      await sleep(wait);
      if (signal && signal.aborted) throw e;
      if (id) id = null;   // asked again below how much is there
    }
  }
}
// a small file: the whole of it again when the connection drops
async function apiUploadRetry(path, file, onWait, signal) {
  for (let tries = 1; ; tries++) {
    const wt = withTimeout(signal, UPLOAD_QUIET);
    try { return await apiUpload(path, file, wt.signal); }
    catch (e) {
      if (signal && signal.aborted) throw e;   // cancelled: no second try
      if (!(e instanceof TypeError) && !(e instanceof DOMException) && !(e.status >= 500 && e.status !== 507 && e.status !== 501)) throw e;   // a DOMException is the request that went quiet
      if (tries >= 5) throw e;
      const wait = Math.min(1000 * 2 ** (tries - 1), 15000); onWait(wait, e); await sleep(wait);
    } finally { wt.done(); }
  }
}
const currentNode = () => state.nodes.find((n) => n.addr === state.target) || null;

// ── Files  (API: GET /api/files/status, /list, /download, /zip, /text; POST /upload, /mkdir, /rename, /delete) ────────
// The file manager.  It works on this node's copy of the synced folders; a change is found within about a second and reaches the other
// nodes at once.  The left side is a tree of the folders; the right side lists the one that is open.  There are no buttons: everything is in
// the right-click menu (and the Menu key / Shift+F10 on the keyboard) of a file, a folder, the tree and the empty space under the list.
// Click selects, Ctrl/Cmd+click adds or removes one, Shift+click selects a range, Ctrl+A selects all, and the menu acts on the selection.
// Files and folders from the computer can be dropped on the list or on a folder in either place.
VIEWS.files = (() => {
  const kept = { folder: "", path: "" };
  let status, tree, box, foot, folders = [], entries = [], truncated = false, seq = 0, busy = false, picker = null, dirPicker = null;
  const sel = new Set();          // the paths of the selected rows
  let term = "", filterBox = null, ftimer = null, treeSeq = 0;   // the filter: what is typed, its box, and the pause before it is asked
  const searching = () => term.trim() !== "" && !trash.on;   // in the trash the filter only narrows what the trash shows
  // where a filter looks: the folder that is open and everything below it; only at the top of the root folder is it every folder
  const scope = () => (hasRoot() && kept.folder === ROOT && !kept.path ? null : { folder: kept.folder, path: kept.path });
  const scopeName = () => { const sc = scope(); return !sc ? "all folders" : (sc.path ? sc.path : sc.folder === ROOT ? "the root folder" : sc.folder); };
  const sk = (e) => (e.folder != null ? e.folder + "/" : "") + e.path;   // a row's key: a match from another folder may share a path
  const fof = (e) => e.folder || kept.folder;
  let anchor = -1, cursor = -1;   // row numbers: where a Shift+click range starts, and the row the keyboard is on
  // It acts when the pointer goes down, not when it comes up: a line that is drawn again while a transfer runs would take the click away.  Once only.
  const stopBtn = (fn) => { let fired = false; const go = () => { if (!fired) { fired = true; fn(); } }; return h("button", { class: "stop", type: "button", title: "Cancel", "aria-label": "Cancel", onpointerdown: (e) => { if (e.button === 0) { e.preventDefault(); go(); } }, onclick: go }, "✕"); };   // a red x on the line of a transfer
  let jobSeq = 0;
  const jobs = new Map();         // the transfers that are running, each on a line of its own in the footer (key → what it says)
  const setJob = (k, node) => { jobs.set(k, node); drawFoot(); };
  const endJob = (k) => { jobs.delete(k); drawFoot(); };
  let progress = "";              // "Uploading 3 of 42" while a transfer runs: said in the footer, not in a bar
  let drawn = "", treeDrawn = "";  // what is on screen, so a poll that finds nothing new leaves it (and the focus in it) alone
  const opened = new Set();       // the tree nodes that are open, by tkey
  const autoOpened = new Set();   // the tree nodes opened for the person once, not again
  const kids = new Map();         // tree node → its folders: { name, mount } (a mount is a synced folder shown inside the root folder)
  const sro = () => !!(state.session && state.session.read_only);   // a read-only account
  const viewing = () => !!state.target && state.target !== CLUSTER && !isGw();   // the Node menu picked another node: its copy is looked at, not changed
  const ro = () => sro() || viewing();
  const canDelete = () => !ro() && !trash.on;   // also from a list of matches: they are deleted where they are
  const canEdit = () => !ro() && !searching() && !trash.on;   // a list of matches is for finding: change things where they are
  const join = (a, b) => (a ? a + "/" : "") + b;
  const parent = (p) => p.split("/").slice(0, -1).join("/");
  const tkey = (fo, p) => fo + "\n" + p;
  let treeRenaming = "";   // the tree node whose name is a text box now (by tkey)
  const leaf = new Set();   // folders known to hold no folder: no arrow
  const whose = () => { const n = currentNode(); return n ? nodeLabel(n) : "this node"; };   // the node the Node menu picked: its trash is what the trash shows
  const trash = { on: false, folder: "", when: "", dir: "" };   // the trash node: the trash of one folder on this node, one level at a time (when: which deletion, dir: where in it)
  const ROOT = "/";   // the name of the root folder, when one is defined: the others are listed inside it
  const hasRoot = () => folders.some((f) => f.id === ROOT);
  // the top of the tree: with a root folder the others hang under it, all but one's own private folder, which is no part of it
  const inRoot = (fo) => fo !== ROOT && fo !== "private" && hasRoot();
  // One's own comes first, above the shared folders.
  const tops = () => (hasRoot() ? folders.filter((f) => f.id === ROOT || f.id === "private") : folders.slice()).sort((a, b) => (b.id === "private") - (a.id === "private"));
  const size = (n) => (n >= 1073741824 ? (n / 1073741824).toFixed(1) + " GB" : n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : n >= 1024 ? (n / 1024).toFixed(1) + " kB" : n + " B");
  const stamp = (u) => (u ? new Date(u * 1000).toLocaleString([], { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) : "");
  const q = (extra, fo) => new URLSearchParams({ folder: fo || kept.folder, ...extra }).toString();
  const icon = (e) => (e.kind === "dir" ? "📁" : e.kind === "link" ? "🔗" : "📄");
  // the list as a table, or as large icons (the same rows, laid out as tiles): remembered in this browser
  let iconView = false;
  try { iconView = localStorage.getItem("filedir.fm.view") === "icons"; } catch (_) { /* no storage: the list */ }
  const plural = (n, one, many) => n.toLocaleString() + " " + (n === 1 ? one : many);

  // a small dialog: a title, a text, optionally one box; onOk gets its value and returns null (done) or an error text
  function ask(title, text, opts, onOk) {
    const input = opts.input != null ? h("input", { type: "text", value: opts.input, autocomplete: "off", spellcheck: "false", "aria-label": opts.label || title }) : null;
    const err = h("div", { class: "notice bad hidden", role: "alert" });
    const d = h("dialog", { class: "cv-dialog", "aria-label": title }, h("h2", {}, title), text ? h("p", { class: "pre-line" }, text) : null, input,
      err,
      h("div", { class: "toolbar" },
        opts.noCancel ? null : h("button", { type: "button", class: "btn", onclick: () => d.close() }, "Cancel"),
        h("button", { type: "button", class: "btn" + (opts.danger ? " danger" : " primary"), onclick: async (ev) => {
          const b = ev.currentTarget, was = b.textContent;
          if (b.disabled) return;
          b.disabled = true; b.textContent = "Working…";   // a slow action must show that it is going on, and not be started twice
          let msg;
          try { msg = await onOk(input ? input.value.trim() : ""); } finally { b.disabled = false; b.textContent = was; }
          if (msg) { err.textContent = msg; err.classList.remove("hidden"); } else { d.close(); }
        } }, opts.ok || "OK")));
    d.addEventListener("close", () => d.remove());
    // Enter presses the last button of the dialog, the one that does it (the first is Cancel)
    if (input) input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); d.querySelector(".toolbar").lastElementChild.click(); } });
    root.append(d); d.showModal();
    if (input) { input.focus(); const dot = input.value.lastIndexOf("."); input.setSelectionRange(0, dot > 0 ? dot : input.value.length); }
  }
  const act = async (fn) => { try { await fn(); await load(); return null; } catch (e) { return e.message; } };

  // ── what can be done (each takes the folder it is for: the tree can act on a folder other than the open one) ──
  const newFolder = (base, fo = kept.folder) => ask("New folder", "", { input: "", label: "Folder name", ok: "Create" }, (v) => (!v ? "Give it a name." : act(() => api("POST", "/api/files/mkdir", { folder: fo, path: join(base, v) }))));
  const newFile = (base, fo = kept.folder) => ask("New text file", "", { input: "", label: "File name", ok: "Create" }, (v) => (!v ? "Give it a name." : act(() => apiUpload("/api/files/upload?" + q({ path: join(base, v) }, fo), new Blob([""])))));
  // the node fetches a web address into the folder in the background: the footer says how far it is (with Cancel), and the list is
  // refreshed when it is done
  async function trackFetch(d, fo) {
    let cancelled = false;
    const cancel = async () => { cancelled = true; try { await api("POST", "/api/files/fetch/cancel", { id: d.id }); } catch (_) { /* it ends by itself then */ } };
    const jk = "fetch:" + d.id;
    const say = (t) => setJob(jk, h("span", {}, t + " ", stopBtn(cancel)));
    const label = (rc, tot) => "Fetching " + d.name + ": " + size(rc) + (tot > 0 ? " of " + size(tot) + " (" + Math.min(100, Math.floor((rc * 100) / tot)) + "%)" : "");
    say(label(0, d.total));
    for (let n = 0; n < 43200 && !cancelled; n++) {   // up to six hours, twice a second
      await new Promise((r) => setTimeout(r, 500));
      let st;
      try { st = (await api("GET", "/api/files/fetch?id=" + encodeURIComponent(d.id))).data; } catch (e) { if (e.message === "unauthenticated") return; endJob(jk); fail(status)(e); return; }
      if (st.state === "running") { say(label(st.received, st.total)); continue; }
      endJob(jk);
      if (st.state === "failed") fail(status)(new Error("Fetching " + d.name + " failed: " + st.error));
      if (st.state === "done") await load();
      return;
    }
    endJob(jk);
  }
  const fetchUrl = (base, fo = kept.folder) => ask("Upload from URL", "The node downloads it into this folder, in the background. Only http and https.", { input: "", label: "Web address", ok: "Fetch" },
    (v) => (!/^https?:\/\//i.test(v.trim()) ? "Give a web address that starts with http:// or https://." : act(async () => {
      const d = (await api("POST", "/api/files/fetch", { folder: fo, dir: base, url: v.trim() })).data;
      trackFetch(d, fo);   // not waited for: the dialog closes and the footer follows the transfer
    })));
  let renamingKey = null;   // the item whose name is being edited in the list
  function rename(e) {   // inline: the name turns into a text box in its row (a row that is not drawn gets the dialog)
    if (!box.querySelector('tr[data-path="' + CSS.escape(e.path) + '"]')) return renameDialog(e);
    renamingKey = sk(e); drawn = ""; drawList();
    const inp = box.querySelector(".fm-rename");
    if (inp) { inp.focus(); const dot = e.kind === "file" ? e.name.lastIndexOf(".") : -1; inp.setSelectionRange(0, dot > 0 ? dot : e.name.length); }
  }
  function endRename() { renamingKey = null; drawn = ""; drawList(); const r = cursor >= 0 ? focusRow(cursor) : null; return r; }
  // a folder renamed in the tree: its name turns into a text box in its row, as in the list
  let treeClick = { key: "", t: 0 }, treeTimer = 0;
  function treeNameClick(fo, p) {   // a slow second click on the open folder's name renames it (a quick one is not a rename)
    const k = tkey(fo, p), now = Date.now();
    const slow = p && !ro() && !trash.on && fo === kept.folder && p === kept.path && treeClick.key === k && now - treeClick.t > 350 && now - treeClick.t < 2500;
    treeClick = { key: k, t: now }; clearTimeout(treeTimer);
    if (slow) treeTimer = setTimeout(() => treeRename(fo, p), 450);
    go(fo, p);
  }
  function treeRename(fo, p) {
    if (!p || ro()) return;
    treeRenaming = tkey(fo, p); treeDrawn = ""; drawTree();
    const inp = tree.querySelector(".fm-rename");
    if (inp) { inp.focus(); inp.select(); }
  }
  function treeRenameInput(fo, p) {
    let done = false;
    const name = p.split("/").pop();
    const finish = (ok) => {
      if (done) return; done = true;
      const v = inp.value.trim();
      treeRenaming = ""; treeDrawn = ""; drawTree();
      const c = tree.querySelector(".tn.cur"); if (c && tree.contains(document.activeElement) === false && ok) c.focus();
      if (!ok || !v || v === name) return;
      if (v.includes("/")) { progress = "A name cannot have a slash in it."; drawFoot(); return; }
      const np = join(parent(p), v);
      act(async () => {
        await api("POST", "/api/files/rename", { folder: fo, from: p, to: np });
        // what was open or kept under the old name follows the new one
        const old = tkey(fo, p) , nw = tkey(fo, np);
        for (const k of [...opened]) if (k === old || k.startsWith(old + "/")) { opened.delete(k); opened.add(nw + k.slice(old.length)); }
        for (const k of [...kids.keys()]) if (k === old || k.startsWith(old + "/")) kids.delete(k);
        if (kept.folder === fo && (kept.path === p || kept.path.startsWith(p + "/"))) kept.path = np + kept.path.slice(p.length);
      }).then((err) => {
        if (err) { progress = "Could not rename: " + err; drawFoot(); setTimeout(() => { if (progress.startsWith("Could not rename")) { progress = ""; drawFoot(); } }, 6000); }
      });
    };
    const inp = h("input", { class: "fm-rename", type: "text", value: name, "aria-label": "New name", spellcheck: "false", autocomplete: "off",
      onkeydown: (ev) => { ev.stopPropagation(); if (ev.key === "Enter") { ev.preventDefault(); finish(true); } else if (ev.key === "Escape") { ev.preventDefault(); finish(false); } },
      onblur: () => finish(true), onclick: (ev) => ev.stopPropagation(), ondblclick: (ev) => ev.stopPropagation(), oncontextmenu: (ev) => ev.stopPropagation() });
    return inp;
  }
  function renameInput(e) {
    let done = false;
    const finish = (ok) => {
      if (done) return; done = true;
      const v = inp.value.trim();
      endRename();
      if (!ok || !v || v === e.name) return;
      if (v.includes("/")) { renameDialog(e); return; }
      act(() => api("POST", "/api/files/rename", { folder: kept.folder, from: e.path, to: join(parent(e.path), v) })).then((err) => {
        if (err) { progress = "Could not rename: " + err; drawFoot(); setTimeout(() => { if (progress.startsWith("Could not rename")) { progress = ""; drawFoot(); } }, 6000); }
      });
    };
    const inp = h("input", { class: "fm-rename", type: "text", value: e.name, "aria-label": "New name", spellcheck: "false", autocomplete: "off",
      onkeydown: (ev) => { ev.stopPropagation(); if (ev.key === "Enter") { ev.preventDefault(); finish(true); } else if (ev.key === "Escape") { ev.preventDefault(); finish(false); } },
      onblur: () => finish(true), onclick: (ev) => ev.stopPropagation(), ondblclick: (ev) => ev.stopPropagation(), oncontextmenu: (ev) => ev.stopPropagation() });
    return inp;
  }
  const renameDialog = (e) => ask("Rename", "", { input: e.name, label: "New name", ok: "Rename" }, (v) => (!v || v.includes("/") ? "Give it a name without a slash." : act(() => api("POST", "/api/files/rename", { folder: kept.folder, from: e.path, to: join(parent(e.path), v) }))));
  // perm (Shift+Delete): no copy is kept in the trash, here or on the other nodes.
  const removeMany = (list, fo = kept.folder, perm = false) => !(list = list.filter((e) => !e.mount)).length ? null : ask(perm ? (list.length === 1 ? "Permanently delete " + list[0].name + "?" : "Permanently delete " + list.length + " items?") : (list.length === 1 ? "Delete " + list[0].name + "?" : "Delete " + list.length + " items?"),
    (list.length === 1 ? (list[0].kind === "dir" ? "The folder and everything in it is" : "The file is") : "These " + list.length + " items, and everything in the folders among them, are") + (perm ? " deleted everywhere and cannot be restored." : " moved to the trash and can be restored if needed."),
    { ok: "Delete", danger: true }, () => act(async () => {
      for (const e of list) await api("POST", "/api/files/delete", { folder: e.folder || fo, path: e.path, ...(perm ? { permanent: true } : {}) });   // a match in the filter says which folder it is in
      sel.clear();
    }));
  const copyText = (t) => { try { navigator.clipboard.writeText(t); } catch (_) { /* the browser did not allow it */ } };
  // ── copy, duplicate, paste and drag between folders (the server copies or moves, also from one synced folder to another) ──
  let clip = null, dragItems = null;   // what Copy ▸ To paste holds, and what is being dragged
  const itemOf = (e) => ({ folder: fof(e), path: e.path, name: e.name, kind: e.kind });
  const movable = (list) => list.filter((e) => !e.mount).map(itemOf);
  const tellErr = (err) => { if (err) fail(status)(new Error(err)); };
  const toClip = (list) => {
    clip = movable(list); if (!clip.length) { clip = null; return; }
    progress = "Copied " + (clip.length === 1 ? clip[0].name : clip.length + " items") + ": right-click a folder, or the empty space, and choose Paste."; drawFoot();
    setTimeout(() => { if (progress.startsWith("Copied ")) { progress = ""; drawFoot(); } }, 6000);
  };
  // put items into a folder (base in synced folder fo): moved when move, else copied; a taken name becomes "name copy" when copying
  const transfer = async (items, fo, base, move) => {
    const todo = items.filter((it) => !(it.folder === fo && (base === it.path || base.startsWith(it.path + "/"))) && !(move && it.folder === fo && parent(it.path) === base));
    if (!todo.length) return;
    tellErr(await act(async () => {
      for (const it of todo) if ((await copyOne({ folder: it.folder, path: it.path, tofolder: fo, to: join(base, it.name), move, unique: !move }, it.name)) === "cancelled") break;
      if (move) sel.clear();
      if (todo.some((it) => it.kind === "dir")) { leaf.delete(tkey(fo, base)); await loadKids(fo, base); }   // the folder it went into has folders in it now, open or not
    }));
  };
  // one copy or move: the server does it in the background and the footer says how far it is (a big file takes minutes)
  const copyOne = async (body, name) => {
    const d = (await api("POST", "/api/files/copy", { ...body, async: true })).data;
    if (!d.id) return;   // done already (a rename inside one folder)
    const cancel = async () => { try { await api("POST", "/api/files/copy/cancel", { id: d.id }); } catch (_) { /* it ends by itself then */ } };
    const jk = "copy:" + d.id;
    const say = (n, tot) => setJob(jk, h("span", {}, (body.move ? "Moving " : "Copying ") + name + ": " + size(n) + (tot > 0 ? " of " + size(tot) + " (" + Math.min(100, Math.floor((n * 100) / tot)) + "%)" : "") + " ", stopBtn(cancel)));
    say(0, d.total);
    try {
      for (let n = 0; n < 43200; n++) {   // up to six hours, twice a second
        await new Promise((r) => setTimeout(r, 500));
        const st = (await api("GET", "/api/files/copy?id=" + encodeURIComponent(d.id))).data;
        if (st.state === "failed") throw new Error((body.move ? "Moving " : "Copying ") + name + " failed: " + st.error);
        if (st.state === "cancelled") return "cancelled";
        if (st.state === "done") return;
        say(st.done, st.total);
      }
    } finally { endJob(jk); }
  };
  const paste = (base, fo) => { if (clip) transfer(clip, fo, base, false); };
  const duplicate = async (list) => tellErr(await act(async () => {
    for (const it of movable(list)) if ((await copyOne({ folder: it.folder, path: it.path, tofolder: it.folder, to: it.path, unique: true }, it.name)) === "cancelled") break;
  }));
  // a download is a plain link the browser follows, so a large file or folder goes to disk as it arrives and not through memory; the
  // session is asked first so that a sign-in that has run out shows the login page and not a failed download
  async function saveFrom(url, name) {
    try { await api("GET", "/api/session", undefined, true); } catch (e) { fail(status)(e); return; }
    const a = h("a", { href: url, download: name || "" });
    document.body.append(a); a.click(); a.remove();
  }
  // the link points at the gateways' own address (an anycast address first, else the VIP), so it can be used by someone else; with none
  // the page's own address is used
  const copyLink = async (e, fo = kept.folder) => {
    let host = "";
    try { host = (await api("GET", "/api/files/status?local=1")).data.link_host || ""; } catch (_) { /* the page's own address then */ }
    copyText((host ? "https://" + host : location.origin) + "/api/files/download?" + q({ path: e.path }, fo));
  };
  // a link anyone can download that one file with, no sign-in, for some days; said plainly, since whoever has it has the file
  const publicLink = (e, fo = kept.folder) => ask("Copy public link", "Anyone who has the link can download this file, without signing in, until it expires. It cannot be taken back before then.",
    { input: "7", label: "Days it works (1 to 30)", ok: "Copy link" }, (v) => {
      const days = Number(v);
      if (!Number.isInteger(days) || days < 1 || days > 30) return "Give a whole number of days, 1 to 30.";
      return act(async () => {
        let host = "";
        try { host = (await api("GET", "/api/files/status?local=1")).data.link_host || ""; } catch (_) { /* the page's own address then */ }
        if (!host && SITE !== "files") throw new Error("There is no gateway address or name to make a public link on: set a VIP FQDN or Anycast FQDN on the gateway (Topology ▸ Edit gateway).");
        const r = await api("POST", "/api/files/share", { folder: fo, path: e.path, days });
        copyText((host ? "https://" + host : location.origin) + r.url);
      });
    });
  const download = (e, fo = kept.folder) => saveFrom("/api/files/download?" + q({ path: e.path }, fo), e.name);
  const downloadZip = (list, fo = kept.folder) => {
    const p = new URLSearchParams({ folder: fo });
    for (const e of list) p.append("path", e.path);
    const url = "/api/files/zip?" + p.toString();
    if (url.length > 7000) { fail(status)(new Error("Too many items for one download. Select fewer, or download a folder.")); return; }
    return saveFrom(url, "");
  };

  // ── upload: files, and whole folders from the picker or dragged from the computer ──
  // items are { path: "dir/sub/name", file } for a file and { path, dir: true } for a folder that is empty (it is made, so it is not lost)
  async function upload(items, base, fo = kept.folder) {
    if (!items.length) return;
    const total = items.length;
    let done = 0, skipped = 0, failed = null, next = 0, cancelled = false;
    const ctl = new AbortController();   // Cancel in the footer: what is going up stops, the rest is not started
    const jk = "upload:" + (++jobSeq);
    const cancel = () => { cancelled = true; ctl.abort(); clearTimeout(timer); clearInterval(ticker); setJob(jk, "Cancelling…"); };
    const live = new Map();   // the big files that are going up now: what they say of themselves
    // one file: "Uploading name: 1.2 GB of 3.3 GB (36%)" and the stop; several: how many are done, and under it what each of the big ones going up now says.
    // The line and its stop are made once and only their text changes, and not more than four times a second: a stop that is made again
    // after every one of thousands of small files is gone from under the pointer before the click is done, and the click does nothing.
    const txt = h("span", {}), more = h("div", {}), box = h("div", {}, h("span", {}, txt, " ", stopBtn(cancel)), more);
    let shown = false, last = 0, timer = null;
    const started = new Map();   // the files that are going up and when each began
    let bigNow = 0; const bigWait = [];   // at most three big files (pieces of 8 MB) at a time
    const takeBig = () => bigNow < 3 ? (bigNow++, Promise.resolve()) : new Promise((ok) => bigWait.push(ok));
    const freeBig = () => { const next = bigWait.shift(); if (next) next(); else bigNow--; };
    const ticker = setInterval(() => { if (!cancelled) paint(); }, 2000);   // a file that has gone quiet says how long it has been
    const paint = () => {
      timer = null; last = Date.now();
      if (cancelled) return;
      const lines = [...live.values()];
      if (total > 1) for (const [it, t0] of started) if (!live.has(it) && Date.now() - t0 > 10000 && lines.length < 4) lines.push(it.path + ": waiting for the node, " + Math.round((Date.now() - t0) / 1000) + " s");   // the one that is holding it up
      txt.textContent = total === 1 && lines.length === 1 ? "Uploading " + lines[0] : "Uploading " + done.toLocaleString() + " of " + total.toLocaleString() + (failed ? "" : "…");
      more.replaceChildren(...(total === 1 ? [] : lines.map((l) => h("div", { class: "muted" }, l))));
      if (!shown) { shown = true; setJob(jk, box); }
    };
    const tell = () => {
      if (cancelled) return;
      const wait = 250 - (Date.now() - last);
      if (!shown || wait <= 0) paint(); else if (!timer) timer = setTimeout(paint, wait);
    };
    const one = async (it) => {
      const p = join(base, it.path), file = it.file;
      if (total === 1) { live.set(it, it.path + " (" + size(file.size) + ")"); tell(); }   // a single small file is gone before it could say more
      if (file.size < UPLOAD_RESUME_MIN) { const r = await apiUploadRetry("/api/files/upload?" + q({ path: p }, fo), file, (ms) => { live.set(it, it.path + ": connection lost, trying again in " + Math.round(ms / 1000) + " s"); tell(); }, ctl.signal); if (r && r.data && r.data.skipped) skipped++; live.delete(it); return; }
      await takeBig();   // twelve small files at once are fine; twelve big ones would fight over the disk and the line
      try {
        const r = await apiUploadResumable(fo, p, file,
          (n, tot) => { live.set(it, it.path + ": " + size(n) + " of " + size(tot) + " (" + Math.floor((n * 100) / tot) + "%)"); tell(); },
          (ms) => { live.set(it, it.path + ": connection lost, trying again in " + Math.round(ms / 1000) + " s"); tell(); }, ctl.signal);
        if (r && r.skipped) skipped++;
      } finally { live.delete(it); freeBig(); }
    };
    tell();
    const worker = async () => {
      while (!failed && !cancelled && next < items.length) {
        const it = items[next++];
        started.set(it, Date.now());
        try {
          if (it.dir) { const r = await api("POST", "/api/files/mkdir", { folder: fo, path: join(base, it.path) }); if (r && r.skipped) skipped++; }
          else await one(it);
          done++; tell();
        } catch (e) { if (!cancelled) failed = { e, name: it.path }; }
        started.delete(it);
      }
    };
    await Promise.all(Array.from({ length: 12 }, worker));   // a dozen at a time: with a round trip for every small file, three left the node idle (a test: 3 workers 775 files/s, 8 912, 16 999, 32 1,219, on a node with no distance to it)
    clearInterval(ticker); clearTimeout(timer);
    endJob(jk);
    if (cancelled) { clear(status).append(h("div", { class: "notice", role: "status" }, "Upload cancelled: " + done.toLocaleString() + " of " + total.toLocaleString() + " were uploaded; the rest was not.")); }
    else if (failed) { if (failed.e.message !== "unauthenticated") { clear(status).append(h("div", { class: "notice bad", role: "alert" }, failed.name + ": " + failed.e.message)); } }
    else if (skipped) clear(status).append(h("div", { class: "notice", role: "status" }, plural(skipped, "item was", "items were") + " left out: the folder's ignore list covers " + (skipped === 1 ? "it" : "them") + "."));
    else clear(status);
    await load();
  }
  const pickFiles = (base, fo = kept.folder) => { picker.onchange = () => { const fs = [...picker.files]; picker.value = ""; upload(fs.map((f) => ({ path: f.name, file: f })), base, fo); }; picker.click(); };
  const pickFolder = (base, fo = kept.folder) => { dirPicker.onchange = () => { const fs = [...dirPicker.files]; dirPicker.value = ""; upload(fs.map((f) => ({ path: f.webkitRelativePath || f.name, file: f })), base, fo); }; dirPicker.click(); };

  // what a drop holds.  This runs inside the drop event: the browser takes the list away when the event is over, so the entries are
  // fetched here and only read afterwards.  A browser that cannot hand over folders gives the plain files.
  const grabDrop = (dt) => {
    const ents = [];
    for (const it of dt.items ? [...dt.items] : []) if (it.kind === "file" && it.webkitGetAsEntry) { const en = it.webkitGetAsEntry(); if (en) ents.push(en); }
    return { ents, files: [...(dt.files || [])] };
  };
  const readAll = (reader) => new Promise((ok, no) => {   // readEntries gives a hundred or so at a time, until it gives none
    const all = [];
    const more = () => reader.readEntries((b) => { if (!b.length) ok(all); else { all.push(...b); more(); } }, no);
    more();
  });
  // The browser hands over a folder one entry at a time, and a file only when it is asked for: with tens of thousands of files, asking one
  // after the other took many seconds with nothing on the screen.  They are asked for sixty at a time, and the footer counts them as they
  // are found (with a stop), so there is something to see at once.
  async function walkEntry(en, prefix, out, st) {
    if (st.stopped) return;
    if (en.isFile) { out.push({ path: prefix + en.name, file: await new Promise((ok, no) => en.file(ok, no)) }); st.found++; st.tell(); return; }
    if (!en.isDirectory) return;
    const list = await readAll(en.createReader());
    if (!list.length) { out.push({ path: prefix + en.name, dir: true }); return; }
    const files = list.filter((c) => c.isFile), dirs = list.filter((c) => !c.isFile);
    for (let i = 0; i < files.length && !st.stopped; i += 60) {
      const got = await Promise.all(files.slice(i, i + 60).map((c) => new Promise((ok, no) => c.file(ok, no))));
      files.slice(i, i + 60).forEach((c, k) => out.push({ path: prefix + en.name + "/" + c.name, file: got[k] }));
      st.found += got.length; st.tell();
    }
    for (const c of dirs) await walkEntry(c, prefix + en.name + "/", out, st);
  }
  async function dropped(grab, base, fo) {
    const out = [], jk = "read:" + (++jobSeq), txt = h("span", {}), st = { stopped: false, found: 0, last: 0, tell: null };
    st.tell = () => { const now = Date.now(); if (now - st.last >= 200) { st.last = now; txt.textContent = "Reading the folder… " + st.found.toLocaleString() + " files"; } };
    setJob(jk, h("div", {}, h("span", {}, txt, " ", stopBtn(() => { st.stopped = true; setJob(jk, "Cancelling…"); }))));
    txt.textContent = "Reading the folder…";
    try {
      if (grab.ents.length) for (const en of grab.ents) await walkEntry(en, "", out, st);
      else for (const f of grab.files) out.push({ path: f.name, file: f });
    } catch (e) { endJob(jk); fail(status)(e); return; }
    endJob(jk);
    if (st.stopped) return;
    await upload(out, base, fo);
  }

  // ── editing a text file ──
  async function edit(e) {
    let t;
    try { t = (await api("GET", "/api/files/text?" + q({ path: e.path }, e.folder))).data; } catch (x) { fail(status)(x); return; }
    if (t.too_big || t.binary) { download(e, fof(e)); return; }   // not something to edit here
    const ta = h("textarea", { class: "fm-edit", spellcheck: "false", "aria-label": "Contents of " + e.name }); ta.value = t.text;
    const err = h("div", { class: "notice bad hidden", role: "alert" });
    const d = h("dialog", { class: "cv-dialog fm-dialog", "aria-label": "Edit " + e.name }, h("h2", {}, e.name), ta, err,
      h("div", { class: "toolbar" },
        ro() ? null : h("button", { type: "button", class: "btn primary", onclick: async () => {
          try { await apiUpload("/api/files/upload?" + q({ path: e.path }, e.folder), new Blob([ta.value])); d.close(); load(); } catch (x) { err.textContent = x.message; err.classList.remove("hidden"); }
        } }, "Save"),
        h("button", { type: "button", class: "btn", onclick: () => d.close() }, ro() ? "Close" : "Cancel")));
    if (ro()) ta.readOnly = true;
    d.addEventListener("close", () => d.remove());
    root.append(d); d.showModal(); ta.focus();
  }
  const go = (fo, p) => {   // open a folder: the tree opens the way to it
    trash.on = false; kept.folder = fo; kept.path = p; sel.clear(); anchor = cursor = -1;
    if (term) { term = ""; if (filterBox) filterBox.value = ""; drawn = ""; }   // going to a folder ends the filter
    // going up (or sideways) closes what was open below the folder, so the tree does not keep the way it came down
    for (const k of [...opened]) { const i = k.indexOf("\n"); if (k.slice(0, i) === fo && k.slice(i + 1).startsWith(p ? p + "/" : "/")) opened.delete(k); }
    if (!p) for (const k of [...opened]) { const i = k.indexOf("\n"); if (k.slice(0, i) === fo && k.slice(i + 1) !== "") opened.delete(k); }
    opened.add(tkey(fo, ""));
    if (inRoot(fo)) opened.add(tkey(ROOT, ""));
    const parts = p ? p.split("/") : [];
    for (let i = 1; i < parts.length; i++) opened.add(tkey(fo, parts.slice(0, i).join("/")));
    return load();
  };
  const goTrash = (fo) => { if (!fo) return; trash.on = true; trash.folder = fo; trash.when = ""; trash.dir = ""; sel.clear(); anchor = cursor = -1; if (term) { term = ""; if (filterBox) filterBox.value = ""; } drawn = ""; return load(); };
  const open = (e) => {
    if (trash.on) {   // a folder of the trash opens, ".." goes back up; a file has nothing to open
      if (e.up) { trash.dir = parent(trash.dir); if (!trash.dir) trash.when = ""; } else if (e.kind === "dir") { trash.when = e.tw; trash.dir = e.rel; } else return;
      sel.clear(); anchor = cursor = -1; drawn = ""; load(); return;
    }
    if (e.kind === "dir") { setFilter("", true); if (e.mount) go(e.mount, ""); else go(fof(e), e.path); } else if (e.kind === "file") edit(e);
  };
  // a match shown in the folder it is in: the filter is cleared and the row selected
  const reveal = async (e) => {
    const fo = fof(e), p = e.path;
    setFilter("", true);
    await go(fo, parent(p));
    sel.add(sk({ path: p })); const i = entries.findIndex((x) => x.path === p); anchor = cursor = i; paintSel(); if (i >= 0) focusRow(i);
  };
  function setFilter(v, quiet) {
    term = v; if (filterBox && filterBox.value !== v) filterBox.value = v;
    sel.clear(); anchor = cursor = -1; drawn = "";
    if (!quiet) load();
  }

  // ── properties ──
  // where the item is on this node's disk (the management GUI only: an end user is not told where a folder is kept)
  const diskPath = (e) => { const f = SITE === "files" ? null : folders.find((x) => x.id === (e.mount || fof(e))); return f && f.path ? f.path.replace(/\/$/, "") + (e.mount || !e.path ? "" : "/" + e.path) : ""; };
  const props = async (list) => {
    if (list.length === 1) {
      const e = list[0];
      // a file and a folder say the same things, in the same order: what it is, its size, where it is, when it changed and by whom
      let sz = e.kind === "dir" ? "" : "Size: " + size(e.size) + " (" + e.size.toLocaleString() + " bytes)", mod = e.mod, by = e.by;
      if (e.kind === "dir") {   // a folder's size is everything under it, all the way down
        try {
          const t = (await api("GET", "/api/files/size?folder=" + encodeURIComponent(e.mount || e.folder || kept.folder) + "&path=" + encodeURIComponent(e.mount ? "" : e.path))).data;
          sz = "Size: " + size(t.bytes) + " (" + t.bytes.toLocaleString() + " bytes) in " + plural(t.files, "file", "files") + " and " + plural(t.dirs, "folder", "folders") + ", everything underneath";
          mod = mod || t.mod; by = by || t.by;
        } catch (x) { sz = "Size: could not be worked out (" + x.message + ")"; }
      }
      ask(e.name, [e.kind === "dir" ? "Folder" : e.kind === "link" ? "Link to " + e.target : "File", e.kind === "link" ? "" : sz,
        "Folder: " + (e.mount || e.folder || kept.folder), "Path: " + e.path, diskPath(e) ? "On disk (this node): " + diskPath(e) : "",
        mod ? "Modified: " + stamp(mod) : "", by ? "Last changed by: " + by : "", e.conflict ? "This is a conflict copy: two nodes changed the file at the same time." : ""].filter(Boolean).join("\n"), { ok: "Close", noCancel: true }, () => null);
      return;
    }
    const dirs = list.filter((e) => e.kind === "dir").length, fl = list.filter((e) => e.kind === "file"), bytes = fl.reduce((a, e) => a + e.size, 0);
    ask(list.length + " items", [plural(fl.length, "file", "files") + ", " + size(bytes) + " (" + bytes.toLocaleString() + " bytes)", plural(dirs, "folder", "folders") + " (their contents are not counted)"].join("\n"), { ok: "Close", noCancel: true }, () => null);
  };

  // ── the menus ──
  const selected = () => entries.filter((e) => sel.has(sk(e)));
  // the trash is each node's own copy of what was deleted or replaced there; it empties itself after the folder's days (30 by default)
  const note = (m) => { progress = m; drawFoot(); setTimeout(() => { if (progress === m) { progress = ""; drawFoot(); } }, 6000); };
  const emptyTrash = async (fo) => {
    let t;
    try { t = (await api("GET", "/api/files/trash?folder=" + encodeURIComponent(fo))).data; } catch (e) { fail(status)(e); return; }
    if (!t.files) { note("The trash of " + (fo === ROOT ? "the root folder" : fo) + " is empty on " + whose() + "."); return; }
    ask("Empty the trash?", "This node's trash of " + (fo === ROOT ? "the root folder" : fo) + " holds " + plural(t.files, "file", "files") + ", " + size(t.bytes) + ". They are deleted for good and cannot be got back. The other nodes keep their own trash.",
      { ok: "Empty trash", danger: true }, () => act(async () => { const r = (await api("POST", "/api/files/trash/empty", { folder: fo })).data; note("Freed " + size(r.bytes) + " (" + plural(r.files, "file", "files") + ")."); }));
  };
  // in the trash: what was deleted or replaced on this node, put back (Restore) or removed for good (Delete)
  const realRows = (list) => list.filter((e) => !e.up);
  const restoreTrash = async (list) => {
    list = realRows(list); let n = 0;
    try { for (const e of list) n += (await api("POST", "/api/files/trash/restore", { folder: trash.folder, when: e.tw, name: e.rel })).data.files; } catch (x) { note("Could not restore: " + x.message); }
    note("Restored " + plural(n, "file", "files") + ", a name that is taken again as “name restored”."); sel.clear(); await load();
  };
  const deleteTrash = (list) => !(list = realRows(list)).length ? null : ask(list.length === 1 ? "Delete " + list[0].name + " for good?" : "Delete " + list.length + " items for good?",
    "They are removed from this node's trash and cannot be got back.", { ok: "Delete", danger: true }, () => act(async () => {
      for (const e of list) await api("POST", "/api/files/trash/delete", { folder: trash.folder, when: e.tw, name: e.rel });
      sel.clear();
    }));
  const trashMenu = (list) => rowMenu([
    ...(list.length === 1 && list[0].kind === "dir" ? [["Open", () => open(list[0])], "-"] : []),
    ["Restore", () => restoreTrash(list)], ["Delete…", () => deleteTrash(list), "danger"], "-",
    ["Empty trash…", () => emptyTrash(trash.folder)],
  ]);
  const trashItem = (fo) => (SITE !== "files" && !sro() && fo ? [["Empty trash…", () => emptyTrash(fo)]] : []);
  const hereItems = (base, fo, where) => (ro() ? [] : [
    ["Upload" + where, [["Files…", () => pickFiles(base, fo)], ["Folder…", () => pickFolder(base, fo)], ["From URL…", () => fetchUrl(base, fo)]]],
    ["New" + where, [["Folder…", () => newFolder(base, fo)], ["File…", () => newFile(base, fo)]]],
    ...(clip ? [["Paste" + where, () => paste(base, fo)]] : []), "-"]);
  const entryMenu = (e) => rowMenu([
    [e.kind === "dir" ? "Open" : "Open / edit", () => open(e)],
    searching() ? ["Show in folder", () => reveal(e)] : null,
    e.kind === "file" ? ["Download", () => download(e, fof(e))] : e.kind === "dir" ? ["Download as zip", () => (e.mount ? downloadZip([{ path: "" }], e.mount) : downloadZip([e], fof(e)))] : null,
    "-",
    ...(e.kind === "dir" && !searching() ? (e.mount ? hereItems("", e.mount, "") : hereItems(e.path, kept.folder, "")) : []),
    // one Copy menu for a file: its link on this site, a public link anyone can use (not for read-only accounts), and its path
    e.mount ? ["Copy path", () => copyText(e.mount)] : ["Copy", [
      ...(!ro() ? [["To paste", () => toClip([e])]] : []), ...(canEdit() ? [["Duplicate", () => duplicate([e])]] : []),
      ...(e.kind === "file" ? [["Link location", () => copyLink(e, fof(e))], ...(!ro() && fof(e) !== "private" ? [["Public link…", () => publicLink(e, fof(e))]] : [])] : []),
      ["Path", () => copyText(e.path)]]],
    ...(canEdit() && !e.mount ? [["Rename…", () => rename(e)], ["Delete…", () => removeMany([e]), "danger"]] : searching() && !ro() && !trash.on && !e.mount ? [["Delete…", () => removeMany([e]), "danger"]] : []),
    "-",
    ["Properties", () => props([e])],
  ].filter(Boolean));
  const manyMenu = (list) => rowMenu([
    ...(new Set(list.map(fof)).size === 1 && !list.some((e) => e.mount) ? [["Download " + list.length + " items as zip", () => downloadZip(list, fof(list[0]))], "-"] : []),
    ["Copy", [...(!ro() && !list.every((e) => e.mount) ? [["To paste", () => toClip(list)]] : []), ...(canEdit() && !list.every((e) => e.mount) ? [["Duplicate", () => duplicate(list)]] : []),
      ["Paths", () => copyText(list.map((e) => e.path).join("\n"))]]],
    ...((canEdit() || (searching() && !ro() && !trash.on)) && !list.some((e) => e.mount) ? [["Delete " + list.length + " items…", () => removeMany(list), "danger"]] : []),
    "-",
    ["Properties", () => props(list)],
  ]);
  const spaceMenu = () => trash.on ? rowMenu([
    ...(entries.length ? [["Select all", () => selectAll()]] : []),
    ["Empty trash…", () => emptyTrash(trash.folder)],
  ]) : searching() ? rowMenu([
    ...(entries.length ? [["Select all", () => selectAll()]] : []),
    ["Clear the filter", () => setFilter("")],
  ]) : rowMenu([
    ...hereItems(kept.path, kept.folder, ""),
    ...(entries.length ? [["Select all", () => selectAll()]] : []),
    ...(kept.folder ? [["Download this folder as zip", () => downloadZip([{ path: kept.path }])]] : []),
    ...trashItem(kept.folder),
  ]);
  // a folder in the tree; path "" is the synced folder itself
  const treeMenu = (fo, p) => rowMenu(groups([   // Open, Download | Upload, New | Rename, Delete | Properties
    [["Open", () => go(fo, p)], ["Download as zip", () => downloadZip([{ path: p }], fo)]],
    hereItems(p, fo, ""),
    p && !ro() ? [["Rename…", () => treeRename(fo, p)], ["Delete…", () => removeMany([{ name: p.split("/").pop(), path: p, kind: "dir" }], fo), "danger"]] : [],
    [["Properties", () => props([{ kind: "dir", name: p ? p.split("/").pop() : (fo === ROOT ? "The root folder" : fo), path: p, folder: fo }])]],
  ]));
  function groups(gs) { const out = []; for (let g of gs) { g = g.filter((x, i, a) => x !== "-" || (i > 0 && i < a.length - 1 && a[i - 1] !== "-")); if (g.length) { if (out.length) out.push("-"); out.push(...g); } } return out; }   // the groups of a menu, a line between those that are there

  // ── selection ──
  function paintSel() {
    const rows = box.querySelectorAll("tr.fm-row");
    rows.forEach((r, i) => {
      const on = entries[i] && sel.has(sk(entries[i]));
      r.classList.toggle("sel", on); r.setAttribute("aria-selected", on ? "true" : "false");
      r.tabIndex = i === (cursor < 0 ? 0 : cursor) ? 0 : -1;
    });
    drawFoot();
  }
  let lastClick = { key: "", t: 0 }, renameTimer = 0;   // a slow second click on the one selected item renames it (a quick one is a double click and opens it)
  function pick(ev, e, i) {   // a click: alone, Ctrl/Cmd adds or removes it, Shift takes the range from where the last click was
    const now = Date.now(), plain = !ev.shiftKey && !ev.ctrlKey && !ev.metaKey;
    const slow = plain && sel.size === 1 && sel.has(sk(e)) && lastClick.key === sk(e) && now - lastClick.t > 350 && now - lastClick.t < 2500;
    lastClick = { key: sk(e), t: now }; clearTimeout(renameTimer);
    if (slow && canEdit() && !e.mount) renameTimer = setTimeout(() => rename(e), 450);
    if (ev.shiftKey && anchor >= 0) {
      const a = Math.min(anchor, i), b = Math.max(anchor, i);
      if (!(ev.ctrlKey || ev.metaKey)) sel.clear();
      for (let j = a; j <= b; j++) sel.add(sk(entries[j]));
    } else if (ev.ctrlKey || ev.metaKey) {
      if (sel.has(sk(e))) sel.delete(sk(e)); else sel.add(sk(e));
      anchor = i;
    } else { sel.clear(); sel.add(sk(e)); anchor = i; if (searching()) showInTree(e); }
    cursor = i; paintSel();
  }
  // a match clicked in the list: the tree opens the way to its folder and marks it (a folder match is marked itself, a file's folder is
  // the one it is in); the list of matches stays as it is
  async function showInTree(e) {
    const fo = fof(e), p = e.mount ? "" : e.kind === "dir" ? e.path : parent(e.path), mine = ++treeSeq;
    const parts = p ? p.split("/") : [];
    opened.add(tkey(fo, ""));
    if (inRoot(fo)) opened.add(tkey(ROOT, ""));
    for (let i = 1; i <= parts.length; i++) opened.add(tkey(fo, parts.slice(0, i).join("/")));
    for (const k of [...opened]) { if (!kids.has(k) && k.startsWith(fo + "\n")) await loadKids(fo, k.slice(fo.length + 1)); }
    if (inRoot(fo) && !kids.has(tkey(ROOT, ""))) await loadKids(ROOT, "");
    if (mine !== treeSeq) return;   // a later click took over
    kept.folder = fo; kept.path = p; treeDrawn = ""; drawTree();
    const c = tree.querySelector(".tn.cur"); if (c) c.scrollIntoView({ block: "nearest" });
  }
  const selectAll = () => { for (const e of entries) sel.add(sk(e)); paintSel(); };
  const focusRow = (i) => { const r = box.querySelectorAll("tr.fm-row")[i]; if (r) { r.focus(); r.scrollIntoView({ block: "nearest" }); } };
  const tileCols = () => { const rs = box.querySelectorAll("tr.fm-row"); if (!rs.length) return 1; const top = rs[0].offsetTop; let n = 0; while (n < rs.length && rs[n].offsetTop === top) n++; return Math.max(1, n); };
  function rowKey(ev, e, i) {
    const k = ev.key;
    if (k === "Enter") { open(e); return; }
    if (k === "ContextMenu" || (k === "F10" && ev.shiftKey)) { ev.preventDefault(); ctx(ev, e, i); return; }
    if (k === "Delete" && trash.on) { ev.preventDefault(); if (!sel.has(sk(e))) { sel.clear(); sel.add(sk(e)); } deleteTrash(selected()); return; }
    if (k === "Delete" && canDelete()) { ev.preventDefault(); if (!sel.has(sk(e))) { sel.clear(); sel.add(sk(e)); } removeMany(selected(), kept.folder, ev.shiftKey); return; }
    if (k === "Escape") { sel.clear(); paintSel(); return; }
    if ((k === "a" || k === "A") && (ev.ctrlKey || ev.metaKey)) { ev.preventDefault(); selectAll(); return; }
    let to = -1;
    const cols = iconView ? tileCols() : 1;   // in the icon view Up and Down go a whole row of tiles, Left and Right one tile
    if (k === "ArrowDown") to = Math.min(entries.length - 1, i + cols); else if (k === "ArrowUp") to = Math.max(0, i - cols);
    else if (iconView && k === "ArrowRight") to = Math.min(entries.length - 1, i + 1); else if (iconView && k === "ArrowLeft") to = Math.max(0, i - 1);
    else if (k === "Home") to = 0; else if (k === "End") to = entries.length - 1;
    else if (k === " " && (ev.ctrlKey || ev.metaKey)) { ev.preventDefault(); pick({ ctrlKey: true }, e, i); return; }
    if (to < 0) return;
    ev.preventDefault();
    if (ev.shiftKey) { if (anchor < 0) anchor = i; pick({ shiftKey: true }, entries[to], to); anchor = Math.min(anchor, entries.length - 1); }
    else if (ev.ctrlKey || ev.metaKey) { cursor = to; paintSel(); }
    else pick({}, entries[to], to);
    focusRow(to);
  }
  function ctx(ev, e, i) {   // right-click (or the Menu key) on a row: what is selected, or just that row when it is not
    if (!sel.has(sk(e))) { sel.clear(); sel.add(sk(e)); anchor = cursor = i; paintSel(); }
    const list = selected();
    if (trash.on) { if (!realRows(list).length) return; trashMenu(realRows(list))(ev); return; }
    (list.length > 1 ? manyMenu(list) : entryMenu(list[0] || e))(ev);
  }

  // ── drawing ──
  function dropTarget(ev) {   // the folder a drop would go into: the folder row under the pointer, else the one that is open
    const row = ev.target.closest ? ev.target.closest("tr.fm-row") : null, ent = row ? entries.find((x) => x.path === row.getAttribute("data-path")) : null;
    return ent && ent.kind === "dir" ? ent.path : kept.path;
  }
  // a peer's error is long (one dial failure for each of its addresses): the footer says the reason once, the full text is its tooltip
  function whyShort(e) {
    const why = [];
    for (const [re, t] of [[/no route to host/i, "no route to host"], [/timeout|timed out|deadline/i, "timed out"], [/refused/i, "connection refused"], [/certificate|x509|tls/i, "certificate problem"], [/no such host/i, "name not found"], [/unreachable/i, "network unreachable"]]) if (re.test(e)) why.push(t);
    return why.length ? why.join(", ") : (e.length > 80 ? e.slice(0, 80) + "…" : e);
  }
  function drawFoot() {
    const f = folders.find((x) => x.id === kept.folder), n = sel.size;
    const bytes = selected().reduce((a, e) => a + (e.kind === "file" ? e.size : 0), 0);
    foot.title = f ? (f.peers || []).filter((x) => x.error).map((x) => (x.name || x.node) + ": " + x.error).join("\n") : "";
    clear(foot).append(...[...jobs.values()].map((n) => h("div", { class: "fm-job" }, n)), progress ? progress : jobs.size ? "" : trash.on ? "Trash of " + (trash.folder === ROOT ? "the root folder" : trash.folder) + " on " + whose() + ": " + (n ? n + " selected" : plural(realRows(entries).length, "item", "items") + (trash.when ? "" : ", newest first")) : searching() && !n ? (truncated ? "More than " + entries.length.toLocaleString() + " matches; the first are shown" : plural(entries.length, "match", "matches")) + " in " + scopeName() : n ? n.toLocaleString() + " selected" + (bytes ? " (" + size(bytes) + ")" : "")
      : f && f.limit ? size(f.bytes) + " of " + size(f.limit).replace(".0 ", " ") + " used"
      : f ? f.files.toLocaleString() + " files, " + f.dirs.toLocaleString() + " folders, " + size(f.bytes) + " in this folder" +
        (f.conflicts ? "; " + f.conflicts + " conflict cop" + (f.conflicts === 1 ? "y" : "ies") : "") + (f.scanned ? "; scanned " + stamp(f.scanned) : "") + (f.error ? ". Problem: " + f.error : "") + ((f.peers || []).filter((x) => x.error).map((x) => ". Not syncing with " + (x.name || x.node) + ": " + whyShort(x.error)).join("")) : "");
  }
  // the column the list is sorted by (a click on its header; a second click turns it round). Folders stay above files. None: the order it came in.
  const order = { key: "", dir: 1 };
  const sortKeys = { name: (e) => e.name, in: (e) => e.folder + "/" + parent(e.path), size: (e) => (e.kind === "file" ? e.size || 0 : -1), mod: (e) => e.mod || 0, by: (e) => e.by || "" };
  function sortEntries() {
    if (!order.key || trash.on) return;
    const f = sortKeys[order.key], d = order.dir;
    const cmp = (a, b) => { const x = f(a), y = f(b); return typeof x === "number" ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true, sensitivity: "base" }); };
    entries = entries.map((e, i) => [e, i]).sort((a, b) => ((a[0].up ? 0 : 1) - (b[0].up ? 0 : 1)) || ((a[0].kind === "dir" ? 0 : 1) - (b[0].kind === "dir" ? 0 : 1)) || d * cmp(a[0], b[0]) || a[1] - b[1]).map((x) => x[0]);
  }
  const sortHead = (key, label, cls) => {
    if (trash.on) return h("th", cls ? { class: cls } : {}, label);
    const on = order.key === key;
    return h("th", { class: (cls ? cls + " " : "") + "sortable", role: "columnheader", "aria-sort": on ? (order.dir > 0 ? "ascending" : "descending") : "none", tabindex: "0", title: "Sort by " + label.toLowerCase(),
      onclick: () => { order.dir = on ? -order.dir : 1; order.key = key; drawn = ""; drawList(); },
      onkeydown: (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); ev.stopPropagation(); ev.currentTarget.click(); } } }, label + (on ? (order.dir > 0 ? " ▲" : " ▼") : ""));
  };
  function drawList() {
    if (renamingKey && box.querySelector(".fm-rename")) return;   // a name being typed is not redrawn under the cursor
    sortEntries();
    const sig = JSON.stringify([searching() ? scopeName() : kept, entries, truncated, ro(), folders.length, term, renamingKey, trash, order, iconView]);   // the matches do not move when the tree does
    if (sig === drawn) { paintSel(); return; }
    drawn = sig;
    const had = box.contains(document.activeElement);
    clear(box);
    if (!folders.length) box.append(h("div", { class: "empty" }, SITE === "files" ? "No folders are shared yet." : "No folders are set up. Add one under Configure ▸ Public Folders."));
    else if (!entries.length && trash.on) box.append(h("div", { class: "empty" }, "The trash is empty on " + whose() + "."));
    else if (!entries.length && term.trim()) box.append(h("div", { class: "empty" }, "Nothing matches “" + term.trim() + "”."));
    else if (!entries.length) box.append(h("div", { class: "empty" }, "Nothing here yet." + (ro() ? "" : " Drop files or folders here, or right-click for the menu.")));
    else box.append(h("table", { class: "fm" + (iconView ? " icons" : ""), role: "grid", "aria-multiselectable": "true" },
      h("thead", {}, h("tr", {}, sortHead("name", "Name"), searching() ? sortHead("in", "In") : null, sortHead("size", "Size", "num"), sortHead("mod", trash.on ? "Deleted" : "Modified"), SITE === "files" ? null : sortHead("by", "Node"))),
      h("tbody", {}, entries.map((e, i) => h("tr", { tabindex: i === 0 ? "0" : "-1", class: "fm-row", role: "row", title: iconView ? e.name + (e.kind === "file" ? "\n" + size(e.size) : "") + (e.mod ? "\n" + stamp(e.mod) : "") + (searching() ? "\n" + parent(e.path) : "") : null, "data-kind": e.kind, "data-path": e.path, "aria-label": e.name, "aria-selected": "false",
        draggable: canEdit() && !e.mount && renamingKey !== sk(e) ? "true" : null,
        ondragstart: canEdit() && !e.mount ? (ev) => {
          if (!sel.has(sk(e))) { sel.clear(); sel.add(sk(e)); paintSel(); }
          dragItems = movable(selected()); ev.dataTransfer.effectAllowed = "copyMove";
          try { ev.dataTransfer.setData("application/x-filedir-items", String(dragItems.length)); } catch (x) { /* a browser that keeps its own types */ }
        } : null,
        ondragend: () => { dragItems = null; for (const x of document.querySelectorAll(".over")) x.classList.remove("over"); },
        onclick: (ev) => pick(ev, e, i), oncontextmenu: (ev) => ctx(ev, e, i), ondblclick: () => { clearTimeout(renameTimer); open(e); }, onkeydown: (ev) => rowKey(ev, e, i) },
        h("td", { role: "gridcell" }, h("span", { class: "ic" }, icon(e)), " ", h("span", { class: "nm" }, renamingKey === sk(e) ? renameInput(e) : e.name), e.conflict ? h("span", { class: "pill tiny" }, "conflict") : null),
        searching() ? h("td", { class: "muted" }, (SITE === "files" && folders.length < 2 ? "" : e.folder + "/") + parent(e.path)) : null,
        h("td", { class: "num" }, e.kind === "file" ? size(e.size) : ""), h("td", {}, stamp(e.mod)), SITE === "files" ? null : h("td", { class: "muted" }, e.by || ""))))));
    if (entries.length) box.append(h("div", { class: "fm-fill" }));   // always some empty space to right-click, however long the list is
    if (truncated) box.append(h("div", { class: "hint" }, "Only the first " + entries.length + " are listed."));
    paintSel();
    if (had && cursor >= 0) focusRow(cursor);
  }
  function treeNode(fo, p, name, depth, out) {
    const k = tkey(fo, p), isOpen = opened.has(k), sub = kids.get(k), here = !trash.on && fo === kept.folder && p === kept.path;
    // inside it: the open folder is below this one (or, for the root, it is another synced folder listed in it)
    const within = !here && ((fo === kept.folder && (p === "" ? kept.path !== "" : kept.path.startsWith(p + "/"))) || (fo === ROOT && p === "" && inRoot(kept.folder)));
    const row = h("div", { class: "tn" + (here ? " cur" : ""), role: "treeitem", "aria-level": String(depth + 1), "aria-expanded": (sub && !sub.length) || leaf.has(k) ? null : String(isOpen), "aria-selected": here ? "true" : "false",
      tabindex: here ? "0" : "-1", "data-folder": fo, "data-path": p, oncontextmenu: treeMenu(fo, p),
      // a folder is dragged onto another folder of the tree (or of the list) to be moved there; Ctrl copies it
      draggable: canEdit() && p ? "true" : null,
      ondragstart: canEdit() && p ? (ev) => {
        dragItems = [{ folder: fo, path: p, name: p.split("/").pop(), kind: "dir" }]; ev.dataTransfer.effectAllowed = "copyMove";
        try { ev.dataTransfer.setData("application/x-filedir-items", "1"); } catch (x) { /* a browser that keeps its own types */ }
      } : null,
      ondragend: () => { dragItems = null; for (const x of document.querySelectorAll(".over")) x.classList.remove("over"); },
      onkeydown: (ev) => {
        if (ev.target.tagName === "INPUT") return;
        if (ev.key === "Enter") go(fo, p);
        else if (ev.key === "F2" && p) { ev.preventDefault(); treeRename(fo, p); }
        else if (ev.key === "Delete" && p && canDelete()) { ev.preventDefault(); removeMany([{ folder: fo, path: p, name: p.split("/").pop(), kind: "dir" }], fo, ev.shiftKey); }
        else if (ev.key === "ArrowRight" && !isOpen) toggle(fo, p);
        else if (ev.key === "ArrowLeft" && isOpen) toggle(fo, p);
        else if (ev.key === "ContextMenu" || (ev.key === "F10" && ev.shiftKey)) treeMenu(fo, p)(ev);
        else if (ev.key === "ArrowDown" || ev.key === "ArrowUp") { const all = [...tree.querySelectorAll(".tn")], i = all.indexOf(ev.currentTarget); const to = all[i + (ev.key === "ArrowDown" ? 1 : -1)]; if (to) { ev.preventDefault(); to.focus(); } }
      } },
      h("button", { type: "button", class: "tw" + ((sub && !sub.length) || leaf.has(k) ? " none" : ""), tabindex: "-1", "aria-hidden": "true", onclick: (ev) => { ev.stopPropagation(); if (allOfThem(ev)) toggleAll(!isOpen); else toggle(fo, p); } }, isOpen ? "▾" : "▸"),
      treeRenaming === k ? h("span", { class: "tl" }, (here || within ? "📂 " : "📁 "), treeRenameInput(fo, p))
        : h("span", { class: "tl", onclick: () => treeNameClick(fo, p), ondblclick: () => clearTimeout(treeTimer) }, (fo === "private" && !p ? "🔒 " : here || within ? "📂 " : "📁 ") + name));   // the folder that is open, and every folder above it, show an open folder
    row.style.paddingLeft = (0.3 + depth * 1.05) + "rem";
    out.push(row);
    if (isOpen && sub) for (const c of sub) { if (c.mount) treeNode(c.mount, "", c.name, depth + 1, out); else treeNode(fo, join(p, c.name), c.name, depth + 1, out); }
  }
  function drawTree() {
    const sig = JSON.stringify([kept, folders.map((f) => f.id), [...opened], [...kids], trash.on, trash.folder, treeRenaming]);
    if (sig === treeDrawn) return;
    if (treeRenaming && treeDrawn && tree.querySelector(".fm-rename")) return;   // a name being typed is not redrawn under the cursor
    treeDrawn = sig;
    const had = tree.contains(document.activeElement);
    const rows = [];
    for (const f of tops()) treeNode(f.id, "", f.id, 0, rows);
    const own = SITE === "files" && folders.some((f) => f.id === "private");   // there the one trash to be had is one's own
    if ((SITE !== "files" || own) && !sro() && folders.length) {   // at the very end: the trash of the open folder
      const fo = own ? "private" : trash.on ? trash.folder : kept.folder;
      rows.push(h("div", { class: "tn trashn" + (trash.on ? " cur" : ""), role: "treeitem", "aria-level": "1", "aria-selected": trash.on ? "true" : "false", tabindex: trash.on ? "0" : "-1", title: "The trash of " + (fo === ROOT ? "the root folder" : fo) + " on " + whose(),
        onclick: () => goTrash(fo), oncontextmenu: (ev) => rowMenu([["Open", () => goTrash(fo)], ["Empty trash…", () => emptyTrash(fo)]])(ev),
        onkeydown: (ev) => { if (ev.key === "Enter") goTrash(fo); } },
        h("span", { class: "tw none", "aria-hidden": "true" }, "▸"), h("span", { class: "tl" }, "🗑 trash")));
    }
    clear(tree).append(...rows);
    if (had) { const c = tree.querySelector(".tn.cur"); if (c) c.focus(); }
  }
  function draw() {
    drawTree(); drawList(); drawFoot();
  }
  // List / Icons: two buttons, one of them pressed
  function viewSwitch() {
    const mk = (icons, label, glyph) => h("button", { type: "button", class: "btn small", title: label, "aria-label": label, "aria-pressed": String(iconView === icons),
      onclick: () => {
        if (iconView === icons) return;
        iconView = icons; try { localStorage.setItem("filedir.fm.view", icons ? "icons" : "list"); } catch (_) { /* not kept */ }
        for (const b of sw.children) b.setAttribute("aria-pressed", String((b === sw.lastChild) === iconView));
        drawn = ""; drawList();
      } }, glyph);
    const sw = h("span", { class: "fm-view" }, mk(false, "List", "☰"), mk(true, "Large icons", "▦"));
    return sw;
  }
  async function loadKids(fo, p) {
    try {
      const r = (await api("GET", "/api/files/list?" + q({ path: p, dirs: "1", limit: "5000" }, fo))).data;
      kids.set(tkey(fo, p), r.entries.map((e) => ({ name: e.name, mount: e.mount || "" })));
      for (const e of r.entries) { const ck = e.mount ? tkey(e.mount, "") : tkey(fo, join(p, e.name)); if (e.has_dirs === false || e.has_dirs === undefined) leaf.add(ck); else leaf.delete(ck); }   // a folder with no folders in it has no arrow
    } catch (e) { kids.set(tkey(fo, p), []); }
  }
  async function toggle(fo, p) {
    const k = tkey(fo, p);
    if (opened.has(k)) opened.delete(k); else { opened.add(k); if (!kids.has(k)) await loadKids(fo, p); }
    treeDrawn = ""; drawTree();
  }
  // Ctrl-click on an arrow: every folder of the tree, level by level.  A level is read from the server only when it is opened, so there is a
  // limit to how many are opened in one go; those left closed are opened by hand, or by doing it again on one of them.
  const OPEN_MAX = 500;
  let allSeq = 0;
  async function toggleAll(on) {
    const mine = ++allSeq;
    if (!on) { opened.clear(); treeDrawn = ""; drawTree(); return; }
    let level = tops().map((f) => [f.id, ""]), n = 0;
    while (level.length && n < OPEN_MAX) {
      const now = level.slice(0, OPEN_MAX - n), next = level.slice(now.length);
      for (let i = 0; i < now.length; i += 8) {
        await Promise.all(now.slice(i, i + 8).map(([fo, p]) => (kids.has(tkey(fo, p)) ? null : loadKids(fo, p))));
        if (mine !== allSeq) return;   // closed again, or asked again, meanwhile
      }
      for (const [fo, p] of now) {
        const k = tkey(fo, p);
        if (!opened.has(k)) { opened.add(k); n++; }
        for (const c of kids.get(k) || []) { const to = c.mount ? [c.mount, ""] : [fo, join(p, c.name)]; if (!leaf.has(tkey(...to))) next.push(to); }
      }
      level = next;
      treeDrawn = ""; drawTree();
    }
  }
  let loadAgain = false;
  async function load() {
    // a reload asked for while one is under way (the list it reads may be from before the change that asked) is not dropped: it runs
    // again as soon as the one under way is done, so a folder just made is there
    if (busy) { loadAgain = true; return; }
    busy = true; const my = ++seq;
    try {
      const st = ((await api("GET", "/api/files/status?local=1")).data.nodes || [])[0];
      folders = (st && st.folders) || [];
      if (!folders.some((f) => f.id === kept.folder)) { kept.folder = hasRoot() ? ROOT : folders.length ? folders[0].id : ""; kept.path = ""; sel.clear(); }
      // each is opened once, the first time it is seen: a person who closes the top folder keeps it closed through the redraws
      for (const k of [kept.folder ? tkey(kept.folder, "") : "", hasRoot() ? tkey(ROOT, "") : ""]) if (k && !autoOpened.has(k)) { autoOpened.add(k); opened.add(k); }
      // the open folders of the tree are asked again, so what other people add or remove shows; a folder that went is closed.
      // They are asked at the same time as the list below, not after it: each action reloads, and the waits added up
      const kidsDone = Promise.all([...opened].slice(0, 60).map((k) => { const i = k.indexOf("\n"); return folders.some((f) => f.id === k.slice(0, i)) ? loadKids(k.slice(0, i), k.slice(i + 1)) : opened.delete(k); }));
      if (trash.on && !folders.some((f) => f.id === trash.folder)) trash.on = false;
      if (trash.on) {
        try {
          const r = (await api("GET", "/api/files/trash/list?" + new URLSearchParams({ folder: trash.folder, when: trash.when, path: trash.dir }))).data;
          if (my !== seq) return;
          entries = r.entries.map((x) => ({ name: x.name, path: x.when + "/" + x.rel, kind: x.kind, size: x.size, mod: x.mod, tw: x.when, rel: x.rel, files: x.files }));
          const tw = term.trim().toLowerCase().split(/\s+/).filter(Boolean);
          if (tw.length) entries = entries.filter((x) => tw.every((w) => x.name.toLowerCase().includes(w)));
          if (trash.when) entries.unshift({ name: "..", path: "/..", kind: "dir", size: 0, up: true });
          truncated = r.truncated; clear(status);
          for (const p of [...sel]) if (!entries.some((e) => sk(e) === p)) sel.delete(p);
          if (cursor >= entries.length) cursor = entries.length - 1;
        } catch (e) { entries = []; fail(status)(e); }
      } else if (searching()) {
        try {
          const r = (await api("GET", "/api/files/search?" + new URLSearchParams({ q: term.trim(), limit: "500", ...(scope() || {}) }))).data;
          if (my !== seq) return;
          entries = r.entries; truncated = r.truncated; clear(status);
          for (const p of [...sel]) if (!entries.some((e) => sk(e) === p)) sel.delete(p);
          if (cursor >= entries.length) cursor = entries.length - 1;
        } catch (e) { entries = []; fail(status)(e); }
      } else if (kept.folder) {
        try {
          const r = (await api("GET", "/api/files/list?" + q({ path: kept.path }))).data;
          if (my !== seq) return;
          entries = r.entries; truncated = r.truncated; clear(status);
          for (const p of [...sel]) if (!entries.some((e) => sk(e) === p)) sel.delete(p);
          if (cursor >= entries.length) cursor = entries.length - 1;
        } catch (e) { if (e.status === 404 && kept.path) { kept.path = ""; busy = false; return load(); } entries = []; fail(status)(e); }
      } else entries = [];
      await kidsDone;
      draw();
    } catch (e) { fail(status)(e); } finally { busy = false; if (loadAgain) { loadAgain = false; load(); } }
  }
  return {
    mount(main) {
      status = h("div", { "aria-live": "polite" });
      if (state.prefill.files != null) { kept.folder = state.prefill.files; kept.path = ""; state.prefill.files = null; }
      drawn = treeDrawn = ""; sel.clear(); anchor = cursor = -1; progress = "";
      foot = h("div", { class: "hint nomargin" });
      tree = h("div", { class: "fm-tree", role: "tree", "aria-label": "Folders",
        oncontextmenu: (e) => { if (e.target === tree && kept.folder) treeMenu(kept.folder, "")(e); } });
      box = h("div", { class: "fm-box", tabindex: "-1",
        oncontextmenu: (e) => { if (e.target === box || e.target.classList.contains("empty") || (e.target.closest && !e.target.closest("tr.fm-row") && !e.target.closest("thead"))) spaceMenu()(e); },
        onclick: (e) => { if (e.target === box || e.target.classList.contains("empty") || e.target.classList.contains("fm-fill")) { sel.clear(); paintSel(); } },
        onkeydown: (e) => {
          if ((e.key === "a" || e.key === "A") && (e.ctrlKey || e.metaKey) && e.target === box) { e.preventDefault(); selectAll(); }
          else if (e.key === "Delete" && e.target === box && sel.size) { e.preventDefault(); if (trash.on) deleteTrash(selected()); else if (canDelete()) removeMany(selected(), kept.folder, e.shiftKey); }   // the selection, with the focus on the list itself (after Ctrl+A, say)
        } });
      picker = h("input", { type: "file", multiple: true, class: "hidden", "aria-label": "Choose files to upload" });
      dirPicker = h("input", { type: "file", multiple: true, webkitdirectory: true, class: "hidden", "aria-label": "Choose a folder to upload" });
      // dropping files and folders from the computer, on the list, on a folder in it, or on a folder in the tree
      const overOf = (e) => (e.target.closest ? e.target.closest("tr.fm-row[data-kind=dir], .tn") : null);
      const hasFiles = (e) => e.dataTransfer && [...(e.dataTransfer.types || [])].includes("Files");
      const clearOver = () => { box.classList.remove("drop"); for (const x of main.querySelectorAll(".over")) x.classList.remove("over"); };
      const dragDest = (e) => {   // where a drag of our own items would go: a folder in the tree, or a folder row (a synced folder in the root counts)
        const tn = e.target.closest ? e.target.closest(".tn") : null;
        if (tn) return tn.classList.contains("trashn") ? null : { fo: tn.getAttribute("data-folder"), base: tn.getAttribute("data-path") };
        const row = e.target.closest ? e.target.closest("tr.fm-row[data-kind=dir]") : null, ent = row ? entries.find((x) => x.path === row.getAttribute("data-path")) : null;
        return ent ? (ent.mount ? { fo: ent.mount, base: "" } : { fo: fof(ent), base: ent.path }) : null;
      };
      const onOver = (e) => {
        if (dragItems) { const d = canEdit() && dragDest(e); if (!d) return; e.preventDefault(); e.dataTransfer.dropEffect = e.ctrlKey || e.metaKey ? "copy" : "move"; clearOver(); const t = overOf(e); if (t) t.classList.add("over"); return; }
        if (!canEdit() || !hasFiles(e)) return; e.preventDefault(); e.dataTransfer.dropEffect = "copy"; clearOver(); const t = overOf(e); if (t) t.classList.add("over"); else box.classList.add("drop"); };
      const onDrop = (e) => {
        if (dragItems) { const d = canEdit() && dragDest(e), items = dragItems; dragItems = null; clearOver(); if (d) { e.preventDefault(); transfer(items, d.fo, d.base, !(e.ctrlKey || e.metaKey)); } return; }
        if (!canEdit() || !hasFiles(e)) return;
        e.preventDefault(); const grab = grabDrop(e.dataTransfer);   // before anything else: see grabDrop
        let fo = kept.folder, base;
        const tn = e.target.closest ? e.target.closest(".tn") : null;
        if (tn) { fo = tn.getAttribute("data-folder"); base = tn.getAttribute("data-path"); } else {
          base = dropTarget(e);
          const row = e.target.closest ? e.target.closest("tr.fm-row") : null, ent = row ? entries.find((x) => x.path === row.getAttribute("data-path")) : null;
          if (ent && ent.mount) { fo = ent.mount; base = ""; }   // a synced folder inside the root: the drop goes into that folder
        }
        clearOver(); dropped(grab, base, fo);
      };
      for (const el of [box, tree]) { el.addEventListener("dragover", onOver); el.addEventListener("dragleave", (e) => { if (!el.contains(e.relatedTarget)) clearOver(); }); el.addEventListener("drop", onDrop); }
      filterBox = h("input", { type: "search", class: "fm-filter", placeholder: "Filter…", "aria-label": "Filter files and folders", spellcheck: "false", autocomplete: "off", value: term,
        oninput: () => { clearTimeout(ftimer); ftimer = setTimeout(() => setFilter(filterBox.value), 250); },
        onkeydown: (e) => {
          if (e.key === "Escape" && filterBox.value) { e.preventDefault(); clearTimeout(ftimer); setFilter(""); }
          else if (e.key === "ArrowDown" && entries.length) { e.preventDefault(); focusRow(Math.max(0, cursor)); }
        } });
      main.append(h("div", { class: "card" }, h("header", { class: "bar fm-head" }, h("h2", {}, tc("Files")), filterBox, viewSwitch()),
        h("div", { class: "body" }, h("div", { class: "fm-wrap" }, tree, box), foot, status, picker, dirPicker)));   // a red message goes below the footer line, not above the page
      busy = false; load();
    },
    async poll() { if (!document.querySelector("dialog[open]") && !progress && !jobs.size && !document.querySelector(".cv-menu")) await load(); },
    poll_ms: 5000,
  };
})();
