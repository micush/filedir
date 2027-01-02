"use strict";
// FileDirector web GUI: what every page shares (state, the API, drawing helpers, the shell, sign-in).  No framework, no
// innerHTML: every value from the server goes through textContent, so nothing it returns can inject markup.
//
// The GUI is classic scripts that share one global scope, loaded in order by index.html (files.html for the files site):
// this file, one file per page (each adds its view to VIEWS), and boot.js last.

const POLL_MS = 2000;
const state = { prefill: {}, topo: { list: [], gid: null, action: null }, session: null, tab: "files", timer: null, cfg: null, cfgMode: "form", cfgInfo: null, usersTab: 0,
  target: null, nodes: [], clustered: false }; // target: address of the node being driven, null = this one
const root = document.getElementById("app");
// The same page serves two sites: the cluster's admin GUI, and the end users' file site on the gateway addresses (files.html), which has
// the Files page and nothing else.  The server decides what each may call; this only decides what is drawn.
const SITE = document.documentElement.dataset.site === "files" ? "files" : "admin";

// Theme: Auto follows the system (prefers-color-scheme); Light and Dark force one.  The choice is kept in this browser only.
const THEMES = [["auto", "Auto"], ["light", "Light"], ["dark", "Dark"]];
const themeGet = () => { try { const t = localStorage.getItem("theme"); return THEMES.some(([k]) => k === t) ? t : "auto"; } catch (_) { return "auto"; } };
const themeApply = (t) => { if (t === "auto") delete document.documentElement.dataset.theme; else document.documentElement.dataset.theme = t; };
themeApply(themeGet());
function themeToggle() {
  const svg = (tag, a) => { const e = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const k in a) e.setAttribute(k, a[k]); return e; };
  const ICON = {
    auto: () => [svg("circle", { cx: 8, cy: 8, r: 6 }), svg("path", { d: "M8 2a6 6 0 0 1 0 12z", fill: "currentColor" })],
    light: () => [svg("circle", { cx: 8, cy: 8, r: 3 }), ...[0, 45, 90, 135, 180, 225, 270, 315].map((a) => svg("path", { d: "M8 1.2v1.6", transform: "rotate(" + a + " 8 8)" }))],
    dark: () => [svg("path", { d: "M13.4 9.6A5.6 5.6 0 0 1 6.4 2.6a5.6 5.6 0 1 0 7 7z" })],
  };
  const btn = h("button", { class: "theme-btn", type: "button" });
  const draw = () => {
    const t = themeGet(), i = THEMES.findIndex(([k]) => k === t), next = THEMES[(i + 1) % THEMES.length];
    const s = svg("svg", { viewBox: "0 0 16 16", width: 16, height: 16, fill: "none", stroke: "currentColor", "stroke-width": 1.5, "stroke-linecap": "round", "aria-hidden": "true" });
    for (const e of ICON[t]()) s.append(e);
    btn.replaceChildren(s);
    btn.title = "Theme: " + THEMES[i][1] + (t === "auto" ? " (follows the system)" : "") + ". Click for " + next[1] + ".";
    btn.setAttribute("aria-label", btn.title);
  };
  btn.addEventListener("click", () => {
    const next = THEMES[(THEMES.findIndex(([k]) => k === themeGet()) + 1) % THEMES.length][0];
    try { if (next === "auto") localStorage.removeItem("theme"); else localStorage.setItem("theme", next); } catch (_) { /* no storage: lasts until reload */ }
    themeApply(next); draw();
  });
  draw();
  return h("div", { class: "nav-theme" }, btn);
}

// A small eye (struck through while the value is shown), drawn with DOM calls: no innerHTML.
function eyeIcon(struck) {
  const NS = "http://www.w3.org/2000/svg";
  const el = (n, a) => { const e = document.createElementNS(NS, n); for (const k in a) e.setAttribute(k, a[k]); return e; };
  const svg = el("svg", { viewBox: "0 0 24 24", width: "14", height: "14", fill: "none", stroke: "currentColor", "stroke-width": "2", "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" });
  svg.append(el("path", { d: "M1.5 12S5.5 5 12 5s10.5 7 10.5 7-4 7-10.5 7S1.5 12 1.5 12z" }), el("circle", { cx: "12", cy: "12", r: "3" }));
  if (struck) svg.append(el("path", { d: "M3 3l18 18" }));
  return svg;
}

// Every password box except the sign-in one gets an eye button beside it, so a saved password, token or key can be read.
(function revealPasswords() {
  const decorate = (inp) => {
    if (inp._rv || inp.getAttribute("autocomplete") === "current-password") return;
    inp._rv = true;
    const b = document.createElement("button");
    b.type = "button"; b.className = "reveal"; b.title = "Show";
    b.append(eyeIcon(false));
    b.setAttribute("aria-pressed", "false");
    b.setAttribute("aria-label", "Show " + (inp.getAttribute("aria-label") || "value"));
    b.addEventListener("click", (e) => {
      e.preventDefault(); e.stopPropagation();
      const on = inp.type === "password";
      inp.type = on ? "text" : "password";
      b.title = on ? "Hide" : "Show";
      b.replaceChildren(eyeIcon(on));
      b.setAttribute("aria-pressed", String(on));
    });
    const wrap = document.createElement("span");
    wrap.className = "reveal-wrap";
    inp.replaceWith(wrap);
    wrap.append(inp, b);
  };
  const scan = (n) => {
    if (n.nodeType !== 1) return;
    if (n.matches("input[type=password]")) decorate(n);
    else n.querySelectorAll("input[type=password]").forEach(decorate);
  };
  new MutationObserver((ms) => ms.forEach((m) => m.addedNodes.forEach(scan))).observe(root, { childList: true, subtree: true });
})();

// The daemon puts its version in BUILD when it serves this file. After an upgrade the daemon restarts with a new
// interface; a page left open notices (the session says which version answers) and reloads itself, but not while
// a dialog is open, a field is being typed in, or a Configure page is open (it may hold changes not yet saved).
const BUILD = "@@BUILD@@";
let reloading = false;
function checkBuild(v) {
  if (reloading || BUILD.charAt(0) === "@" || !v || String(v) === BUILD) return;
  reloading = true;
  const go = () => {
    const a = document.activeElement, typing = a && (a.tagName === "TEXTAREA" || a.tagName === "SELECT" || (a.tagName === "INPUT" && a.type !== "checkbox" && a.type !== "radio" && a.type !== "button"));
    if (document.querySelector("dialog[open]") || typing || String(state.tab).startsWith("cfg")) { setTimeout(go, 3000); return; }
    location.reload();
  };
  go();
}
setInterval(() => {
  if (!state.session || document.hidden || reloading) return;
  api("GET", "/api/session", undefined, true).then((s) => checkBuild(s && s.version)).catch(() => { /* the daemon is restarting: look again next time */ });
}, 15000);

// ── DOM helper ────────────────────────────────────────────────────────────
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === false || v == null) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) { el.addEventListener(k.slice(2), v); (el.__on = el.__on || {})[k.slice(2)] = v; }
    else if (k === "value") el.value = v;
    else if (v === true) el.setAttribute(k, "");
    else el.setAttribute(k, v);
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid == null || kid === false) continue;
    el.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
const clear = (el) => { while (el.firstChild) el.removeChild(el.firstChild); return el; };
// A filter box: words must all match (AND, also written out); OR makes alternatives; a ! before a word (!dns), or NOT, means "does not match".
// "phx AND !dns" and "phx !dns" both find what has phx and not dns; "phx OR sea" finds either.  `match(test)` asks test(word) for each word.
function parseFilter(text) {
  const groups = [[]];
  let pend = false;   // a "not" waits for the word it applies to
  for (const raw of String(text || "").toLowerCase().split(/\s+/).filter(Boolean)) {
    if (raw === "and") { pend = false; continue; }
    if (raw === "or") { pend = false; if (groups[groups.length - 1].length) groups.push([]); continue; }
    if (raw === "not") { pend = !pend; continue; }
    const w = raw.replace(/^!+/, ""), neg = ((raw.length - w.length) % 2 === 1) !== pend;
    pend = false;
    if (w) groups[groups.length - 1].push({ w, neg });
  }
  const gs = groups.filter((g) => g.length);
  return { empty: !gs.length, match: (test) => !gs.length || gs.some((g) => g.every((t) => !!test(t.w) !== t.neg)) };
}
// morph makes the children of dst the same as the children of src, reusing the elements that are already there (only
// their text and attributes are patched).  A page that is redrawn on a timer uses it so that what the browser keeps
// about an element survives the redraw: the position of a horizontal scroll bar, a text selection.  Emptying a
// container and building it again, which these pages did, destroys every scroll box in it, so a scroll bar that had been
// moved sprang back and the bars flashed on every redraw.  Only for markup without event handlers: the handlers are
// not copied.  An inline style is skipped too (the page's policy allows it only through the CSSOM, so the caller sets it).
function morph(dst, src) {
  const from = Array.from(src.childNodes);
  from.forEach((s, i) => {
    const d = dst.childNodes[i];
    if (!d) { dst.appendChild(s); return; }
    if (d.nodeType !== s.nodeType || d.nodeName !== s.nodeName) { dst.replaceChild(s, d); return; }
    if (s.nodeType !== 1) { if (d.nodeValue !== s.nodeValue) d.nodeValue = s.nodeValue; return; }
    for (const at of Array.from(d.attributes)) if (at.name !== "style" && !s.hasAttribute(at.name)) d.removeAttribute(at.name);
    for (const at of Array.from(s.attributes)) if (at.name !== "style" && d.getAttribute(at.name) !== at.value) d.setAttribute(at.name, at.value);
    // handlers: the new element's replace the old ones (they close over the new data)
    const dOn = d.__on || {}, sOn = s.__on || {};
    for (const ev of Object.keys(dOn)) if (dOn[ev] !== sOn[ev]) d.removeEventListener(ev, dOn[ev]);
    for (const ev of Object.keys(sOn)) if (dOn[ev] !== sOn[ev]) d.addEventListener(ev, sOn[ev]);
    d.__on = sOn;
    // form state is a property, not an attribute; what the person is typing into is left alone
    if (d.nodeName === "INPUT" && d !== document.activeElement) { if (d.type === "checkbox" || d.type === "radio") d.checked = s.checked; else if (d.value !== s.value) d.value = s.value; }
    if (d.nodeName === "INPUT" || d.nodeName === "BUTTON") d.disabled = s.disabled;
    morph(d, s);
  });
  while (dst.childNodes.length > from.length) dst.removeChild(dst.lastChild);
}
// fill(el, ...kids): what `clear(el).append(...kids)` does, but el keeps the elements it already has (see morph), so the
// scroll boxes inside it are not destroyed and re-created by every poll.
const fill = (el, ...kids) => { morph(el, h("div", {}, ...kids)); return el; };
// tc(text): a card heading in title case ("Upload a release" -> "Upload a Release").  Short joining words stay small (but not
// first); a word that already has a capital after its first letter (BGP, NTS, GUI) is left as it is, and so is what follows a
// hyphen ("Kiss-o'-death", "Policy-Based").
const SMALL_WORDS = new Set(["a", "an", "and", "as", "at", "but", "by", "for", "in", "nor", "of", "on", "or", "per", "the", "to", "via", "vs"]);
const tc = (t) => (typeof t !== "string" ? t : t.replace(/(?<![\w'’-])[A-Za-z][A-Za-z'’]*/g, (w, i) => ((i > 0 && SMALL_WORDS.has(w)) || /[A-Z]/.test(w.slice(1)) ? w : w[0].toUpperCase() + w.slice(1))));
const pill = (text, kind) => h("span", { class: "pill " + (kind || "") }, text);
// what lldpd is doing on a node (GET /api/lldp), in a few words; the same as `filedir --lldp`
const lldpWords = (st) => !st.installed ? "lldpd is not installed on this node"
  : st.deferred ? (st.running ? "Running, managed in DNSDirector on this host" : "Stopped: DNSDirector is on this host and decides")
  : st.running ? "Running" : st.enabled ? "Stopped: see the log" : "Stopped";

// ── API ───────────────────────────────────────────────────────────────────
// Everything follows the node picked in the top bar (relayed through the node
// you are logged in to) except the login itself.  The picker's own list of
// nodes is asked of the login node explicitly (api(..., true)).
const TRASH_API = /^\/api\/files\/(trash(\/|\?|$)|list\?|search\?|size\?|text\?|status\?local=1|speedtest$)/;   // the exceptions: a trash is each node's own, and the Files page looks at the picked node's copy of the folders (the rest of its API acts on the node signed in to)
const LOCAL_API = /^\/api\/(login|logout|session|proxy|tshoot\/download|files)(\/|\?|$)/;   // the files are the same on every node, and a transfer is made with the node signed in to: the Files page ignores the Node menu
// The Node menu's "Cluster" entry: Monitor ▸ Node shows every node's numbers added together (the node you are logged in to
// asks the others), and Monitor ▸ Capture captures on every node.  Only those pages offer it, and only their requests change;
// anything else a page asks goes to this node as before.
const CLUSTER = "*cluster";
// Node and Capture also offer each gateway: the nodes that serve it, together like Cluster.
const GW = "*gw:";
const GW_TABS = ["host", "capture"];   // the pages that offer the gateways
const isGw = () => typeof state.target === "string" && state.target.startsWith(GW);
const gwTitle = (g) => g.name || String(g.vip4 || g.vip6 || "").split("/")[0] || "gateway " + g.group_id;
const gwItems = () => (state.gws || []).map((g) => {
  const n = state.nodes.filter((p) => !(g.excluded_nodes || []).includes(p.node_id)).length;
  return n ? [GW + g.group_id, "Gateway " + gwTitle(g) + " (" + n + ")", false] : null;
}).filter(Boolean);
const many = () => state.target === CLUSTER || isGw();   // a page about several nodes: every node, or a gateway's own
const CLUSTER_TABS = ["host", "capture"];
const CLUSTER_API = [[/^\/api\/host(\?|$)/, "/api/clusterhost"]];
function route(path) {
  if (isGw()) { const to = /^\/api\/host(\?|$)/.test(path) ? "/api/clusterhost" : ""; return to ? path.replace(/^\/api\/[a-z]+/, to) + (path.includes("?") ? "&" : "?") + "gw=" + encodeURIComponent(state.target.slice(GW.length)) : path; }
  if (state.target === CLUSTER) {
    for (const [re, to] of CLUSTER_API) if (re.test(path)) return path.replace(/^\/api\/[a-z]+/, to);
    return path;
  }
  if (!state.target || (LOCAL_API.test(path) && !TRASH_API.test(path))) return path;
  return "/api/proxy?node=" + encodeURIComponent(state.target) + "&path=" + encodeURIComponent(path);
}
async function api(method, path, body, local) {
  const orig = path;
  if (!local) path = route(path);
  const headers = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (state.session && method !== "GET") headers["X-CSRF-Token"] = state.session.csrf;
  const res = await fetch(path, {
    method, headers, credentials: "same-origin",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch (_) { /* non-JSON error */ }
  if (res.status === 401 && orig !== "/api/login") {
    stopAllTimers();
    state.session = null;
    showLogin();
    throw new Error("unauthenticated");
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || res.statusText || "request failed");
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

// Upload raw bytes (release archive); the CSRF token still applies.
async function apiUpload(path, file, signal) {
  const res = await fetch(route(path), {
    method: "POST", credentials: "same-origin",
    headers: { "Content-Type": "application/octet-stream", "X-CSRF-Token": state.session.csrf },
    body: file, signal,
  });
  let data = null;
  try { data = await res.json(); } catch (_) { /* non-JSON error */ }
  if (res.status === 401) { stopAllTimers(); state.session = null; showLogin(); throw new Error("unauthenticated"); }
  if (!res.ok) throw Object.assign(new Error((data && data.error) || res.statusText || "upload failed"), { status: res.status });
  return data;
}

// Download a file the daemon builds (a capture): fetched with the session, named by the server's Content-Disposition.
async function apiDownload(path, fallback) {
  const res = await fetch(route(path), { credentials: "same-origin" });
  if (res.status === 401) { stopAllTimers(); state.session = null; showLogin(); throw new Error("unauthenticated"); }
  if (!res.ok) {
    let data = null;
    try { data = await res.json(); } catch (_) { /* not JSON */ }
    throw new Error((data && data.error) || res.statusText || "download failed");
  }
  const m = /filename="?([^";]+)"?/.exec(res.headers.get("Content-Disposition") || "");
  const a = h("a", { href: URL.createObjectURL(await res.blob()), download: m ? m[1] : fallback });
  document.body.append(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 4000);
}

// ── login ─────────────────────────────────────────────────────────────────
function showLogin(message) {
  stopAllTimers();
  // Already showing the form (a late 401 from a request still in flight): leave
  // it alone, so nothing being typed is wiped.
  if (!message && root.querySelector("form input[name=username]")) return;
  clear(root);
  const err = h("div", { class: "notice bad hidden", role: "alert" });
  if (message) { err.textContent = message; err.classList.remove("hidden"); }
  const user = h("input", { type: "text", name: "username", autocomplete: "username", required: true, autofocus: true, autocapitalize: "none", spellcheck: "false" });
  const pass = h("input", { type: "password", name: "password", autocomplete: "current-password", required: true });
  const btn = h("button", { class: "btn primary", type: "submit" }, "Log in");
  let lockTimer = null;
  const setLocked = (on) => { user.disabled = pass.disabled = btn.disabled = on; };
  // Locked out: disable the form and count down to the end of the lockout.
  function lockFor(secs) {
    const end = Date.now() + secs * 1000;
    setLocked(true);
    clearInterval(lockTimer);
    const tick = () => {
      const left = Math.ceil((end - Date.now()) / 1000);
      if (!form.isConnected) { clearInterval(lockTimer); return; }
      if (left <= 0) {
        clearInterval(lockTimer);
        setLocked(false);
        err.classList.add("hidden");
        user.focus();
        return;
      }
      err.textContent = "Too many failed attempts.";
      err.classList.remove("hidden");
    };
    tick();
    lockTimer = setInterval(tick, 1000);
  }
  const form = h("form", {
    onsubmit: async (e) => {
      e.preventDefault();
      btn.disabled = true;
      err.classList.add("hidden");
      try {
        state.session = await api("POST", "/api/login", { username: user.value, password: pass.value });
        checkBuild(state.session.version);
        pass.value = "";
        showShell();
      } catch (ex) {
        pass.value = "";
        const d = ex.data || {};
        // a wrong name or password, not a server that is busy or away: the box shakes.  From here and not from the style sheet, so that it
        // does on a system that asks for less motion too.
        if (ex.status === 401 || ex.status === 429) form.closest(".card").animate([0, -12, 12, -12, 12, -12, 12, -6, 0].map((x) => ({ transform: "translateX(" + x + "px)" })), { duration: 500, easing: "ease-in-out" });
        if (ex.status === 429 && d.retry_after) { lockFor(d.retry_after); return; }
        err.textContent = ex.message;
        err.classList.remove("hidden");
        pass.focus();
        btn.disabled = false;
      }
    },
  },
    h("label", { class: "f" }, "Username", user),
    h("label", { class: "f" }, "Password", pass),
    btn);
  const ssoBox = h("div", { class: "sso-buttons hidden" });
  root.append(h("div", { class: "login-wrap" }, h("div", { class: "login" },
    h("div", { class: "card" }, h("div", { class: "body" },
      h("h1", {}, "FileDirector"),
      form, ssoBox)), err)));
  user.focus();
  // back from a failed single sign-on: say why
  try {
    const sp = new URLSearchParams(location.search);
    if (sp.get("sso_error")) { err.textContent = sp.get("sso_error"); err.classList.remove("hidden"); history.replaceState(null, "", location.pathname); }
  } catch (_) { /* no message */ }
  // already locked out (page reloaded)? show it before anything is typed
  fetch("/api/login/state", { credentials: "same-origin" }).then((r) => r.json()).then((d) => {
    if (d.locked && d.retry_after) lockFor(d.retry_after);
    // the providers that are set up: a full-page trip to the provider and back (no script on the way)
    for (const p of d.sso || []) ssoBox.append(h("a", { class: "btn sso", href: "/api/sso/start?p=" + encodeURIComponent(p.id) }, "Sign in with " + p.title));
    if ((d.sso || []).length) ssoBox.classList.remove("hidden");
  }).catch(() => { /* the form still works */ });
}

// ── shell / navigation ────────────────────────────────────────────────────
// Sidebar groups: one open at a time; the group holding the current page is open.
// Topology comes first; its items are the gateways themselves (filled in from the daemon).
const TOPO = "Topology";
const FILES = "Files";   // its own entry above Topology: no list under it
const NAV_GROUPS = [
  ["Configure", [["cfg_general", "Settings"], ["cfg_groups", "Gateways"], ["cfg_mcp", "MCP"], ["cfg_privacy", "Privacy"], ["cfg_files", "Public Folders"], ["private", "Private folders"], ["cfg_web", "Web GUI"], ["cfg_monitoring", "Monitoring"], ["cfg_alerts", "Alerts"], ["cfg_backup", "Backup"], ["anycast", "Anycast"], ["users", "Users"]]],
  ["Operate", [["node", "Node"], ["cluster", "Cluster"], ["anycastop", "Anycast"], ["scheduler", "Scheduler"], ["history", "History"], ["updates", "Upgrade"]]],
  ["Monitor", [["files_status", "Files"], ["mcpusage", "MCP"], ["host", "Node"], ["gateways", "Gateways"], ["nodes", "Cluster"], ["anycaststatus", "Anycast"], ["alerts", "Alerts"], ["capture", "Capture"], ["log", "Log"]]],
];
const TABS = [["files", FILES], ["topology", TOPO]].concat(NAV_GROUPS.flatMap(([, items]) => items));
const groupOf = (id) => (id === "files" ? FILES : id === "topology" ? TOPO : (NAV_GROUPS.find(([, items]) => items.some(([i]) => i === id)) || [null])[0]);
const bareIP = (a) => (a || "").split("/")[0];

// The gateways listed under Topology: bare address, a status dot, nothing else.
async function refreshTopoNav() {
  try {
    // always the node you signed in to, and the gateway's state for the cluster as a whole (from its nodes), so the dot does not change with the Node menu
    const r = await api("GET", "/api/canvas?own=1", undefined, true);
    state.topo.list = (r.data || []).map((g) => ({ id: g.group_id, label: g.name || bareIP(g.vip4) || bareIP(g.vip6) || "gateway " + g.group_id,
      status: g.cluster_status || g.status, title: "Group " + g.group_id + (g.name ? " · " + (bareIP(g.vip4) || bareIP(g.vip6)) : "") + " — " + (g.cluster_status ? g.cluster_detail : g.detail) }));
  } catch (_) { return; }
  state.topo.list.sort((a, b) => a.label.localeCompare(b.label, undefined, { numeric: true, sensitivity: "base" }) || a.id - b.id);   // alphabetical (10.0.0.2 before 10.0.0.10)
  if (!state.topo.list.some((g) => g.id === state.topo.gid)) state.topo.gid = state.topo.list.length ? state.topo.list[0].id : null;
  renderTopoNav();
}
// A red warning triangle on Monitor ▸ Alerts (and on the Monitor heading, which may be folded) while the node picked in the top bar has an alert
// that is open, not acknowledged and not silenced.
const alertMark = () => {
  const m = h("span", { class: "alert-mark", role: "img", title: "There is an alert that needs attention", "aria-label": "alert" });
  m.innerHTML = '<svg viewBox="0 0 16 16" width="15" height="15" aria-hidden="true"><path d="M8 1.4 15 14H1z" fill="#fff" stroke="#d32f2f" stroke-width="1.6" stroke-linejoin="round"/><path d="M8 5.9v3.9M8 11.3v1" stroke="#d32f2f" stroke-width="1.7" stroke-linecap="round"/></svg>';
  return m;
};
async function refreshAlertMark() {
  let on = false;
  try {
    const v = (await api("GET", "/api/alerts")).data;
    on = (v.alerts || []).some((a) => !a.closed && !a.acked && !a.silenced_until);
  } catch (_) { return; }
  const marks = [root.querySelector('.nav-item[data-tab="alerts"]'), root.querySelector('.nav-group[data-group="Monitor"] .nav-group-label')];
  for (const el of marks) {
    if (!el) continue;
    const old = el.querySelector(".alert-mark");
    if (on && !old) el.append(alertMark());
    else if (!on && old) old.remove();
  }
}
function renderTopoNav() {
  const box = root.querySelector('.nav-group[data-group="' + TOPO + '"] .nav-items');
  if (!box) return;
  const here = state.tab === "topology";
  clear(box).append(...state.topo.list.map((g) => h("button", { type: "button", class: "nav-item", title: g.title, "data-gw": g.id,
      "aria-current": here && g.id === state.topo.gid ? "page" : null,
      onclick: () => { state.topo.gid = g.id; selectTab("topology"); },
      oncontextmenu: rowMenu([["Rename", () => { state.topo.gid = g.id; state.topo.action = "rename"; selectTab("topology"); }],
        ["MCP", () => selectTab("cfg_mcp")],
        ["Delete", () => { state.topo.gid = g.id; state.topo.action = "delete"; selectTab("topology"); }, "danger"]]) },
    h("span", { class: "dot st-" + g.status }), g.label)),
    h("button", { type: "button", class: "nav-item add", onclick: () => { state.topo.action = "new"; selectTab("topology"); } }, "＋ New gateway"));
}

// Ctrl-click (on a Mac ⌘-click) on a chevron opens or closes all of its kind: what was clicked goes the other way, and the rest go with
// it.  The cards and lines that fold (<details>), all of the page or the dialog, do it here. The tree of the Files page does it where it is drawn.
const allOfThem = (e) => e.ctrlKey || e.metaKey;
document.addEventListener("click", (e) => {
  const sum = allOfThem(e) && !e.defaultPrevented && e.target.closest ? e.target.closest("summary") : null, one = sum && sum.parentElement;
  if (!one || one.tagName !== "DETAILS") return;
  const inner = e.target.closest("a,button,input,select,label");
  if (inner && sum.contains(inner)) return;
  e.preventDefault();
  const open = !one.open;
  for (const d of (one.closest("dialog,[role=dialog],#main") || document).querySelectorAll("details")) d.open = open;
});

// The sidebar has one group open, the one of the page shown; navAll (Ctrl-click) keeps all of them open until a heading is clicked again.
// Files (single) has nothing under it: "open" marks it as the page shown.
let navAll = false;
function navGroups(isOpen) {
  for (const g of root.querySelectorAll(".nav-group")) {
    const label = g.querySelector(".nav-group-label"), open = isOpen(g.dataset.group, g.classList.contains("single"), label.classList.contains("open"));
    label.classList.toggle("open", open);
    label.setAttribute("aria-expanded", String(open));
    g.querySelector(".nav-items").classList.toggle("hidden", !open);
  }
}
const openNavGroup = (name) => navGroups((g, single) => (navAll && !single) || g === name);

// The files site: the Files page under a thin header, and nothing else
function showFilesShell() {
  stopAllTimers();
  clear(root);
  const s = state.session;
  root.append(h("div", { class: "fsite" },
    h("header", { class: "fsite-head" }, h("div", { class: "brand" }, "FileDirector"), h("span", { class: "grow" }),
      h("span", { class: "who" }, s.user + (s.read_only ? " (read only)" : "")), themeToggle(),
      h("button", { class: "btn small", type: "button", onclick: logout }, "Sign out")),
    h("main", { id: "main", class: "fsite-main" })));
  state.tab = "files"; state.target = null;
  VIEWS.files.mount(document.getElementById("main"));
  startPolling(VIEWS.files.poll);
}

// a download link opened before signing in comes back here as /?next=/api/files/download?...: after the sign-in, go on to it
function followNext() {
  const n = new URLSearchParams(location.search).get("next") || "";
  if (SITE === "files" && /^\/api\/files\/(download|zip)\?/.test(n)) {
    // only ever this site's own download route: the address is rebuilt from its parts and its origin checked, whatever the text was
    let u; try { u = new URL(n, location.origin); } catch (_) { return false; }
    if (u.origin !== location.origin || !/^\/api\/files\/(download|zip)$/.test(u.pathname)) return false;
    history.replaceState(null, "", location.pathname); location.assign(u.pathname + u.search); return true;
  }
  return false;
}
function showShell() {
  if (SITE === "files") { showFilesShell(); followNext(); return; }
  stopAllTimers();
  clear(root);
  const s = state.session;
  const groups = [[FILES, []], [TOPO, []]].concat(NAV_GROUPS).map(([name, items]) => h("div", { class: "nav-group" + (name === FILES ? " single" : ""), "data-group": name },
    h("button", { type: "button", class: "nav-group-label", "aria-expanded": "false",
      onclick: (e) => {
        const single = e.currentTarget.parentElement.classList.contains("single");
        if (allOfThem(e) && !single) { navAll = e.currentTarget.getAttribute("aria-expanded") !== "true"; navGroups((g, one, was) => (one ? was : navAll)); return; }
        navAll = navAll && single;
        if (name === FILES) selectTab("files"); else if (name === TOPO) selectTab("topology"); else openNavGroup(name);
      } },
      h("span", { class: "nav-chevron" }), name),
    h("div", { class: "nav-items hidden" },
      items.map(([id, label]) => h("button", { type: "button", class: "nav-item", "data-tab": id, onclick: () => selectTab(id) }, label)))));
  const nav = h("nav", { class: "side", "aria-label": "Sections" },
    h("div", { class: "mark" }, h("div", { class: "brand" }, "FileDirector"),
      h("div", { class: "muted small" }, "v" + s.version + (s.hostname && s.hostname.toLowerCase() !== "filedir" ? " · " + s.hostname : ""))),
    h("div", { class: "nav-section" }, groups),
    themeToggle(),
    h("div", { class: "nav-footer" },
      h("div", { class: "who" }, "Signed in as ", h("strong", {}, s.user)),
      h("button", { class: "nav-signout", type: "button", onclick: logout }, "Sign out")));
  root.append(helpControls());
  root.append(h("div", { class: "shell" }, nav,
    h("div", { class: "content" },
      h("div", { id: "topbar", class: "topbar hidden" }),
      h("div", { id: "banner", class: "banner" }),
      h("main", { id: "main" }))));
  state.target = null;
  state.nodes = [];
  state.clustered = false;
  document.body.classList.remove("remote");
  certBanner();
  refreshTopoNav();
  refreshNodes();
  state.topoTimer = setInterval(() => { if (!document.hidden) refreshTopoNav(); }, 4000);
  state.nodesTimer = setInterval(() => { if (!document.hidden) refreshNodes(); }, 6000);
  refreshAlertMark();
  state.alertTimer = setInterval(() => { if (!document.hidden) refreshAlertMark(); }, 5000);
  let wanted = location.hash.slice(1);
  if (wanted === "canvas") wanted = "topology"; // the page's old name: keep old bookmarks working
  if (wanted === "neighbors") wanted = "nodes"; // likewise
  if (wanted === "power" || wanted === "gateway") wanted = "node"; // Power and the short-lived Gateway page became Operate ▸ Node
  if (wanted === "bgpstatus") wanted = "anycaststatus"; // Monitor ▸ BGP became Monitor ▸ Anycast
  if (wanted === "bgp") wanted = "anycast"; // likewise Configure ▸ BGP
  if (wanted === "certificate") wanted = "cfg_web"; // moved under Configure ▸ Web GUI
  if (wanted === "config") wanted = "cfg_general"; // Configure ▸ Settings was split into one page per tab
  if (wanted === "cfg_cluster") { wanted = "cfg_general"; state.settingsTab = "cluster"; } // moved under Configure ▸ Settings
  selectTab(TABS.some(([id]) => id === wanted) ? wanted : "files");
}

async function logout() {
  try { await api("POST", "/api/logout", {}); } catch (_) { /* already gone */ }
  stopAllTimers();
  state.target = null;
  document.body.classList.remove("remote");
  state.session = null;
  showLogin();
}

function selectTab(id) {
  state.tab = id;
  if (state.target === CLUSTER && !CLUSTER_TABS.includes(id)) state.target = null;   // the other pages are about one node: back to this one
  if (isGw() && !GW_TABS.includes(id)) state.target = null;
  renderTopbar();   // the Cluster entry is on the menu for Statistics and Monitor ▸ Node only
  history.replaceState(null, "", "#" + id);
  for (const b of root.querySelectorAll("nav.side .nav-item[data-tab]")) {
    if (b.dataset.tab === id) b.setAttribute("aria-current", "page"); else b.removeAttribute("aria-current");
  }
  const grp = groupOf(id);
  if (grp) openNavGroup(grp);
  renderTopoNav();
  stopPolling();
  const main = clear(document.getElementById("main"));
  const view = VIEWS[id];
  view.mount(main);
  if (document.getElementById("help-panel") && document.getElementById("help-panel").classList.contains("open")) fillHelp();
  if (view.poll) {
    startPolling(view.poll);
  }
}

// ── help: the "?" in the top right, a slide-out panel for the current page ──
// Content is data in help.js (FILEDIR_HELP); this builds it with DOM calls only.
function richText(str) {
  const out = [];
  for (const part of String(str).split(/(\*\*[^*]+\*\*|`[^`]+`|\*[^*]+\*)/)) {
    if (!part) continue;
    if (part.startsWith("**")) out.push(h("strong", {}, part.slice(2, -2)));
    else if (part.startsWith("`")) out.push(h("code", {}, part.slice(1, -1)));
    else if (part.startsWith("*") && part.length > 2) out.push(h("em", {}, part.slice(1, -1)));
    else out.push(part);
  }
  return out;
}
function helpBody(topic) {
  const t = FILEDIR_HELP[topic] || FILEDIR_HELP._default;
  const kids = t.body.map((blk) => {
    if (typeof blk === "string") return h("p", {}, richText(blk));
    if (blk[0] === "h") return h("h3", {}, blk[1]);
    if (blk[0] === "ul") return h("ul", {}, blk[1].map((li) => h("li", {}, richText(li))));
    if (blk[0] === "ol") return h("ol", {}, blk[1].map((li) => h("li", {}, richText(li))));
    if (blk[0] === "note") return h("p", { class: "help-note" }, richText(blk[1]));
    if (blk[0] === "fields") return h("dl", { class: "help-fields" }, blk[1].flatMap(([name, text]) => [h("dt", {}, name), h("dd", {}, richText(text))]));
    if (blk[0] === "cli") return h("div", {}, h("h3", {}, "Command line"), h("pre", { class: "help-cli" }, blk[1]));
    return null;
  });
  return [t.title, kids];
}
function helpControls() {
  const overlay = h("div", { class: "help-overlay hidden", id: "help-overlay" });
  const title = h("h2", { id: "help-title" });
  const body = h("div", { class: "help-panel-body", id: "help-body" });
  // Find: every match in the page's help is marked; Enter goes to the next one, Shift+Enter to the one before, Esc empties the box
  const find = h("input", { type: "text", class: "help-find", id: "help-find", placeholder: "Find", "aria-label": "Find in help", autocomplete: "off", spellcheck: "false",
    oninput: () => markHelp(true),
    onkeydown: (ev) => {
      if (ev.key === "Enter") { ev.preventDefault(); stepHelp(ev.shiftKey ? -1 : 1); }
      else if (ev.key === "Escape" && find.value) { ev.stopPropagation(); find.value = ""; markHelp(true); }
    } });
  const panel = h("aside", { class: "help-panel", id: "help-panel", "aria-hidden": "true", "aria-label": "Help" },
    h("div", { class: "help-panel-header" }, title),
    h("div", { class: "help-find-row" }, find, h("span", { class: "help-find-count muted small", id: "help-find-count" })), body);
  const btn = h("button", { class: "help-btn", id: "help-btn", type: "button", title: "Help for this page", "aria-label": "Help",
    onclick: () => setHelp(!panel.classList.contains("open")) }, "?");
  overlay.addEventListener("click", () => setHelp(false));
  return h("div", {}, btn, overlay, panel);
}
// Opening (and every page change while open) fills the panel for the current page.
function setHelp(open) {
  const panel = document.getElementById("help-panel"), overlay = document.getElementById("help-overlay");
  if (!panel) return;
  if (open) fillHelp();
  panel.classList.toggle("open", !!open);
  overlay.classList.toggle("hidden", !open);
  panel.setAttribute("aria-hidden", open ? "false" : "true");
  const b = document.getElementById("help-btn");
  b.setAttribute("aria-label", open ? "Close help" : "Help");
  b.title = open ? "Close help (Esc)" : "Help for this page";
}
let helpHits = [], helpAt = 0;
function markHelp(jump) {
  const body = document.getElementById("help-body"), box = document.getElementById("help-find"), count = document.getElementById("help-find-count");
  if (!body || !box) return;
  for (const m of body.querySelectorAll("mark.help-hit")) m.replaceWith(document.createTextNode(m.textContent));   // take the old marks out
  body.normalize();
  helpHits = []; helpAt = 0;
  const q = box.value.toLowerCase();
  if (q) {
    const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
    const texts = [];
    for (let n = walker.nextNode(); n; n = walker.nextNode()) texts.push(n);
    for (const node of texts) {
      let cur = node;
      for (let i = cur.data.toLowerCase().indexOf(q); i >= 0; i = cur.data.toLowerCase().indexOf(q)) {
        const hit = cur.splitText(i), rest = hit.splitText(q.length);
        const m = h("mark", { class: "help-hit" }, hit.data);
        hit.replaceWith(m);
        helpHits.push(m);
        cur = rest;
      }
    }
  }
  count.textContent = q ? (helpHits.length ? "1 / " + helpHits.length : "0") : "";
  if (helpHits.length) stepHelp(0, jump);
}
// the current match gets its own colour and is scrolled into view
function stepHelp(d, jump = true) {
  if (!helpHits.length) return;
  helpHits[helpAt].classList.remove("cur");
  helpAt = (helpAt + d + helpHits.length) % helpHits.length;
  const m = helpHits[helpAt];
  m.classList.add("cur");
  document.getElementById("help-find-count").textContent = (helpAt + 1) + " / " + helpHits.length;
  if (jump) m.scrollIntoView({ block: "center" });
}
// Which panel the help shows: one for every page, and for every tab and sub-tab of a page that has them.
function helpTopicKey() {
  const k = (() => {
    switch (state.tab) {
    case "cfg_general": return state.settingsTab === "cluster" ? "config_cluster" : state.settingsTab === "upgrades" ? "config_upgrades" : state.settingsTab === "dns" ? "config_dns" : state.settingsTab === "general" ? "config_general" : "config_logs";
    case "cfg_groups": return "config_groups";
    case "cfg_files": return "config_files";
    case "cfg_web": return "config_web";
    case "anycast": return "anycast_" + (state.anycastTab === 1 ? "ospf" : "bgp");
    case "anycaststatus": return "anycaststatus_" + (state.anycastMonTab === 1 ? "ospf" : "bgp");
    case "anycastop": return "anycastop_" + (state.anycastOpTab === 1 ? "ospf" : "bgp");
    case "cfg_alerts": return "config_alerts";
    case "cfg_backup": return "config_backup";
    case "cfg_mcp": return "config_mcp";
    case "cfg_privacy": return "config_privacy";
    case "cfg_monitoring": return state.monTab === 1 ? "config_metrics" : "config_snmp";
    case "users": return state.usersTab === 1 ? "users_ldap" : state.usersTab === 2 ? "users_sso" + (state.ssoTab >= 0 ? state.ssoTab : 0) : "users_local";
    default: return state.tab;
    }
  })();
  return FILEDIR_HELP[k] ? k : state.tab;
}
// a tab inside a page was changed: if the help is open, show the panel of that tab
function refreshHelp() {
  const pn = document.getElementById("help-panel");
  if (pn && pn.classList.contains("open")) fillHelp();
}
function fillHelp() {
  const topic = helpTopicKey();
  const [t, kids] = helpBody(topic);
  document.getElementById("help-title").textContent = t;
  const body = clear(document.getElementById("help-body"));
  body.append(...kids);
  body.scrollTop = 0;
  markHelp(false);   // a word typed in Find stays marked on the next page's help
}
document.addEventListener("keydown", (ev) => { if (ev.key === "Escape") setHelp(false); });

// ── node picker (top right) ────────────────────────────────────────────────
const selfNode = () => state.nodes.find((n) => n.self) || null;
// the host name, or the address too when two nodes share a name
const nodeLabel = (n) => {
  if (!n) return "this node";
  if (!n.hostname) return n.addr;
  return state.nodes.filter((x) => x.hostname === n.hostname).length > 1 ? n.hostname + " (" + n.addr + ")" : n.hostname;
};

async function refreshNodes() {
  let v;
  try { v = (await api("GET", "/api/cluster", undefined, true)).data; } catch (_) { return; }
  state.clustered = !!(v && v.enabled && (v.peers || []).length > 1);
  state.nodes = state.clustered ? v.peers : [];
  if (GW_TABS.includes(state.tab) && state.nodes.length >= 2 && Date.now() - (state.gwsAt || 0) > 20000) {   // the gateways for the Node menu
    state.gwsAt = Date.now();
    try { state.gws = ((await api("GET", "/api/config", undefined, true)).config || {}).groups || []; } catch (_) { /* the last list stays */ }
  }
  if (state.target === CLUSTER || isGw() ? state.nodes.length < 2 : state.target && !state.nodes.some((n) => n.addr === state.target && !n.self)) setTarget(null);
  renderTopbar();
}

function renderTopbar() {
  const bar = document.getElementById("topbar");
  if (!bar) return;
  // The nodes are asked for every few seconds; the bar is only redrawn when what it shows changed, and not at all while one of its
  // pickers has the focus (redrawing it shut an open list).
  const view = [state.tab, state.target];
  const sig = JSON.stringify([view, GW_TABS.includes(state.tab) ? gwItems() : null, state.nodes.map((n) => [n.addr, nodeLabel(n), n.is_primary, n.reachable, !!n.self])]);
  if (bar.dataset.sig === sig) return;
  if (bar.contains(document.activeElement) && bar.dataset.view === JSON.stringify(view)) return;
  bar.dataset.sig = sig;
  bar.dataset.view = JSON.stringify(view);
  clear(bar);
  const rows = [];
  if (state.nodes.length >= 2) {
    const sel = h("select", { id: "node-pick", "aria-label": "Node to configure and monitor", onchange: (e) => setTarget(e.target.value || null) });
    const self = selfNode();
    sel.append(h("option", { value: "" }, nodeLabel(self) + " (this node)"));
    for (const n of state.nodes.filter((x) => !x.self)) {
      const o = h("option", { value: n.addr }, nodeLabel(n) + (n.is_primary ? " · primary" : "") + (n.reachable ? "" : n.checking ? " · checking…" : " · unreachable"));
      if (!n.reachable && n.addr !== state.target) o.disabled = true;
      sel.append(o);
    }
    if (GW_TABS.includes(state.tab)) for (const [value, text] of gwItems()) sel.append(h("option", { value }, text));   // nodes, then gateways, then the whole cluster
    if (CLUSTER_TABS.includes(state.tab)) sel.append(h("option", { value: CLUSTER }, "Cluster (" + state.nodes.length + ")"));
    sel.value = state.target || "";
    rows.push(h("div", { class: "tbrow tbnode" }, h("label", { for: "node-pick", class: "muted small" }, "Node"), sel));
  }
  bar.classList.toggle("hidden", rows.length === 0);
  bar.append(...rows);
}

function setTarget(addr) {
  if ((addr || null) === state.target) return;
  state.target = addr || null;
  document.body.classList.toggle("remote", !!state.target && state.target !== CLUSTER && !isGw());   // another node's page is marked; the cluster's is no node
  renderTopbar();
  state.topo.action = null;   // the gateway picked stays picked: the sidebar list is the signed-in node's, whichever node is driven
  refreshTopoNav();
  certBanner();
  if (document.getElementById("main")) selectTab(state.tab);
}

function startPolling(fn) {
  const tick = async () => { if (!document.hidden) { try { await fn(); } catch (_) { /* shown by view */ } } };
  tick();
  state.timer = setInterval(tick, POLL_MS);
}
function stopPolling() { if (state.timer) clearInterval(state.timer); state.timer = null; }
// Every timer the signed-in shell owns.  A session that ends by itself (an
// update restarts the daemon, an idle timeout) must stop the sidebar and node
// pollers too: they kept getting 401 and redrew the login form every few
// seconds, wiping what was being typed (it looked like the form blinking).
function stopAllTimers() {
  stopPolling();
  if (state.topoTimer) clearInterval(state.topoTimer);
  if (state.nodesTimer) clearInterval(state.nodesTimer);
  if (state.alertTimer) clearInterval(state.alertTimer);
  state.topoTimer = state.nodesTimer = state.alertTimer = null;
}
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && state.timer && VIEWS[state.tab].poll) VIEWS[state.tab].poll().catch(() => {});
});

// partialLast: the range ends inside the last bucket (more than one bucket, so there is something left to draw)
const partialLast = (d, len) => len > 2 && d.to < d.start + len * d.step;
// the canary soak: a node that took a new update first shows an hourglass until the others are let go (sec = seconds left)
const soakTip = (sec) => "soaking: " + sec + "s remaining";
const soakMark = (sec) => (sec > 0 ? [" ", h("span", { class: "soak", title: soakTip(sec), "aria-label": soakTip(sec) }, "⏳")] : null);
// right-click menu items are written plain: no … after a label that opens a dialog
function plain(l) { return typeof l === "string" ? l.replace(/…(?=$| \()/, "") : l; }
function errorBox(el, msg) {
  clear(el).append(h("div", { class: "notice bad", role: "alert" }, msg));
}

// ── views ─────────────────────────────────────────────────────────────────
const VIEWS = {};

// Shown only when this node is part of a multi-node cluster.
const sharedTag = (f) => (f.shared && state.clustered
  ? h("span", { class: "pill info tiny", title: "Replicated from the cluster's primary. Changes made here are accepted by the primary first." }, "shared") : null);
// A table cell whose text is cut by its box (an ellipsis) shows the whole text as a tooltip when the pointer reaches it; a cell with a tooltip of its own keeps it.
function cutTip(e) {
  const td = e.target.closest && e.target.closest("td");
  if (td && !td.title && td.scrollWidth > td.clientWidth) td.title = td.textContent.trim();
}

// The address an MCP client connects to: the first gateway's shared (VIP) address on the MCP port (443 unless set), not the
// address of the node the page was opened on.  Set when a page that knows the configuration is drawn.
let mcpBaseURL = "";
function vipBase(cfg) {
  const gs = ((cfg && cfg.groups) || []).slice().sort((a, b) => a.group_id - b.group_id);
  const g = gs.find((x) => x.vip4) || gs.find((x) => x.vip6);
  if (!g) return "";
  const ip = (g.vip4 || g.vip6).split("/")[0];
  const port = (cfg.settings && cfg.settings.mcp_port) || 443;   // the MCP listener on the gateway address, not the GUI's port
  return "https://" + (ip.includes(":") ? "[" + ip + "]" : ip) + (port === 443 ? "" : ":" + port);
}
function randomKey() {
  const b = new Uint8Array(32);
  crypto.getRandomValues(b);
  return "filedir_" + btoa(String.fromCharCode(...b)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}
function dialog(title, body) {
  const d = h("dialog", { class: "cv-dialog", "aria-label": title });
  const close = () => { try { d.close(); } catch (_) { /* closed */ } d.remove(); };
  d.addEventListener("close", () => d.remove());
  d.append(h("h2", {}, title), ...body(close));
  root.append(d);
  d.showModal();
  return d;
}
// A right-click menu for a table row: items are [label, handler, "danger"?]. Reuses the Topology menu's look.
let rowMenuEl = null, rowSubEl = null;
const closeRowSub = () => { if (rowSubEl) { rowSubEl.remove(); rowSubEl = null; } if (rowMenuEl) rowMenuEl.querySelectorAll(".has-sub.open").forEach((b) => b.classList.remove("open")); };
// an item whose handler is an array is a sub-menu: [label, [[label, handler], ...]]; it opens beside the item
const openRowSub = (btn, subItems) => {
  closeRowSub();
  btn.classList.add("open");
  rowSubEl = h("div", { class: "cv-menu", role: "menu" }, subItems.map((it) => h("button", { type: "button", role: "menuitem", onclick: () => { closeRowMenu(); it[1](); } }, plain(it[0]))));
  document.body.append(rowSubEl);
  const br = btn.getBoundingClientRect(), r = rowSubEl.getBoundingClientRect();
  const left = br.right + r.width + 4 <= window.innerWidth ? br.right - 2 : Math.max(4, br.left - r.width + 2);
  rowSubEl.style.left = left + "px";
  rowSubEl.style.top = Math.max(4, Math.min(br.top - 4, window.innerHeight - r.height - 4)) + "px";
};
const rowMenuClick = (e) => {
  const b = e.target.closest ? e.target.closest("button.has-sub") : null;
  if (b && rowMenuEl && rowMenuEl.contains(b)) { e.stopPropagation(); e.preventDefault(); b.dispatchEvent(new Event("opensub")); return; }
  closeRowMenu();
};
const closeRowMenu = () => {
  if (!rowMenuEl) return;
  closeRowSub();
  rowMenuEl.remove(); rowMenuEl = null;
  document.removeEventListener("click", rowMenuClick, true);
  document.removeEventListener("keydown", rowMenuKey, true);
  window.removeEventListener("blur", closeRowMenu);
  window.removeEventListener("resize", closeRowMenu);
};
const rowMenuKey = (e) => {
  if (e.key === "Escape") { e.preventDefault(); closeRowMenu(); return; }
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  e.preventDefault();
  const items = [...rowMenuEl.querySelectorAll("button")], i = items.indexOf(document.activeElement);
  if (e.key === "ArrowRight" && document.activeElement.classList.contains("has-sub")) { document.activeElement.dispatchEvent(new Event("opensub")); if (rowSubEl) rowSubEl.querySelector("button").focus(); return; }
  items[(i + (e.key === "ArrowDown" ? 1 : items.length - 1)) % items.length].focus();
};
const rowMenu = (items) => (e) => {
  e.preventDefault(); e.stopPropagation();
  closeRowMenu();
  // "-" between items draws a line between groups
  rowMenuEl = h("div", { class: "cv-menu", role: "menu" }, items.map((it) => {
    if (it === "-") return h("div", { class: "sep", role: "separator" });
    if (Array.isArray(it[1])) {
      const b = h("button", { type: "button", role: "menuitem", class: "has-sub", "aria-haspopup": "true" }, plain(it[0]), h("span", {}, "▸"));
      b.addEventListener("opensub", () => openRowSub(b, it[1]));
      b.addEventListener("mouseenter", () => openRowSub(b, it[1]));
      return b;
    }
    const b = h("button", { type: "button", role: "menuitem", class: it[2] || "", onclick: () => { closeRowMenu(); it[1](); } }, plain(it[0]));
    b.addEventListener("mouseenter", closeRowSub);
    return b;
  }));
  document.body.append(rowMenuEl);
  const r = rowMenuEl.getBoundingClientRect(), b = e.target.getBoundingClientRect ? e.target.getBoundingClientRect() : { left: 0, bottom: 0 };
  const x = e.clientX || b.left, y = e.clientY || b.bottom;
  rowMenuEl.style.left = Math.max(4, Math.min(x, window.innerWidth - r.width - 4)) + "px";
  rowMenuEl.style.top = Math.max(4, Math.min(y, window.innerHeight - r.height - 4)) + "px";
  rowMenuEl.querySelector("button").focus();
  document.addEventListener("click", rowMenuClick, true);
  document.addEventListener("keydown", rowMenuKey, true);
  window.addEventListener("blur", closeRowMenu);
  window.addEventListener("resize", closeRowMenu);
};
// ── network tools on an address: right-click ▸ Ping, Traceroute, Scan, Lookup, Whois ──
// Ping, Traceroute and Scan run on the node picked in the Node menu and are polled until they are done; Lookup and Whois answer at once.
const netToolTitles = { ping: "Ping", trace: "Traceroute", scan: "Scan", lookup: "Lookup", whois: "Whois" };
const whoisRows = (w) => [["Name", w.name], ["IPv4", w.ipv4], ["IPv6", w.ipv6], ["Network", w.network], ["Net name", w.netname], ["Organisation", w.org], ["Country", w.country], ["Origin AS", w.origin],
  ["Registrar", w.registrar], ["Registrant", w.registrant], ["Registered", w.registered], ["Updated", w.updated], ["Expires", w.expires], ["Name servers", (w.name_servers || []).join(", ")], ["Server", w.server]].filter((r) => r[1]);
function netToolDialog(kind, target) {
  let stop = false, timer = 0;
  const out = h("pre", { class: "mono nettool-out" }, "running...");
  const hops = h("div", {});
  const say = (t) => { out.textContent = t; };
  const hopTable = (list) => clear(hops).append(...(list && list.length ? [h("table", { class: "qflows" },
    h("thead", {}, h("tr", {}, ["#", "Hop", "Loss", "Sent", "Last", "Avg", "Best", "Worst"].map((x, i) => h("th", { class: i > 1 ? "num" : "" }, x)))),
    h("tbody", {}, list.map((p, i) => h("tr", {}, h("td", {}, String(i + 1)), h("td", { class: "mono" }, p.name ? p.name + " " : "", h("span", { class: p.name ? "muted small" : "" }, p.addr || "???")),
      h("td", { class: "num" }, (p.loss || 0).toFixed(0) + "%"), h("td", { class: "num" }, String(p.sent)), ...[p.last, p.avg, p.best, p.worst].map((v) => h("td", { class: "num" }, (v || 0).toFixed(1)))))))] : []));
  const poll = async (getPath, startBody, startPath) => {
    try {
      let j = (await api("POST", startPath, startBody)).data;
      while (!stop) {
        if (j.hops) hopTable(j.hops);
        if (j.state === "running") say(j.text || "running...");
        else { say(j.text || (j.state === "done" ? "(no output)" : j.state)); return; }
        await new Promise((r) => { timer = setTimeout(r, 1000); });
        if (stop) return;
        j = (await api("GET", getPath)).data;
      }
    } catch (e) { say("Error: " + e.message); }
  };
  const q = encodeURIComponent(target);
  (async () => {
    try {
      if (kind === "ping") await poll("/api/nettool?kind=ping&client=" + q, { kind: "ping", client: target }, "/api/nettool");
      else if (kind === "trace") await poll("/api/nettool?kind=trace&client=" + q, { kind: "trace", client: target }, "/api/nettool");
      else if (kind === "scan") await poll("/api/scan?client=" + q, { client: target }, "/api/scan");
      else if (kind === "lookup") {
        const r = (await api("GET", "/api/hostlookup?lookup=" + q)).data;
        say(r.found ? (r.kind === "name" ? target + " is " + r.name : target + " is " + r.addr) : r.error || "nothing found");
      } else {
        const w = (await api("GET", "/api/whois?lookup=" + q)).data;
        const rows = whoisRows(w);
        say(rows.length ? rows.map((r) => r[0].padEnd(14) + r[1]).join("\n") : w.note || "no registration data found");
      }
    } catch (e) { say("Error: " + e.message); }
  })();
  const d = dialog(netToolTitles[kind] + " " + target, (close) => {
    const end = () => { stop = true; clearTimeout(timer); close(); };
    return [hops, out, h("div", { class: "toolbar nettool-bar" }, h("button", { class: "btn", type: "button", onclick: end }, "Close"))];
  });
  d.classList.add("nettool");   // the output box scrolls by itself (style.css), so the popup itself keeps no room for a scrollbar
  d.addEventListener("close", () => { stop = true; clearTimeout(timer); });
}
// the menu entries for one host; a list of addresses (a conversation) gets a submenu per address
const netToolItems = (a) => Object.keys(netToolTitles).map((k) => [netToolTitles[k], () => netToolDialog(k, a)]);
const netToolMenu = (...addrs) => {
  const list = addrs.filter(Boolean);
  return list.length === 1 ? netToolItems(list[0]) : list.map((a) => [a, netToolItems(a)]);
};
const when = (t) => (t && !String(t).startsWith("0001") ? new Date(t).toLocaleString() : "–");
// The cluster's member table: the Cluster page passes a remove handler (right-click a node ▸ Remove), the Monitor page none.
// The Monitor page (named) has the node's name and its addresses in two columns; the cluster address is the name's tooltip.
const membersTable = (v, onRemove, named) => {
  const roleOf = (p) => (p.is_primary ? "primary" : (p.role || "replica"));
  const rows = v.peers.map((p) => h("tr", Object.assign({ class: p.self ? "local" : "" }, onRemove && !p.self ? { tabindex: "0", oncontextmenu: rowMenu([["Delete", () => onRemove(p), "danger"]]) } : {}),
    named ? h("td", { class: "nname", title: p.addr }, p.hostname || p.addr, p.self ? " ★" : "", soakMark(p.soak_sec)) : h("td", { class: "mono" }, p.addr, p.self ? " ★" : "", soakMark(p.soak_sec)),
    named ? h("td", { class: "mono" }, (p.ips && p.ips.length) ? p.ips.map((ip) => h("div", {}, ip)) : "–") : null,
    h("td", {}, pill(roleOf(p), p.is_primary ? "ok" : "info")),
    h("td", {}, p.reachable ? pill("yes", "ok") : p.checking ? pill("checking…", "info") : p.restarting ? pill("restarting", "info") : pill("NO", "bad"), p.updating || p.restarting ? [" ", pill("updating", "warn")] : null),
    h("td", { class: "num" }, p.reachable ? p.epoch : "–"),
    h("td", { class: "num" }, p.version || "–"), h("td", { class: "num" }, p.source_version || "–"),
    h("td", {}, p.self ? "now" : when(p.last_seen)),
    h("td", { class: "wrap muted" }, p.error || "")));
  return h("div", { class: "scroll" }, h("table", { class: named ? "tight" : null },
    h("thead", {}, h("tr", {}, (named ? ["Node name", "Node IP"] : ["Node"]).concat(["Role", "Reachable", "Epoch", "Running", "Source", "Last seen", ""]).map((t, i) => h("th", { class: i >= (named ? 4 : 3) && i <= (named ? 6 : 5) ? "num" : "" }, t)))),
    h("tbody", {}, rows)));
};
const say = (el, kind, ...msg) => kind !== "bad" ? clear(el) : clear(el).append(h("div", { class: "notice " + kind, role: kind === "bad" ? "alert" : "status" }, ...msg));
const fail = (el) => (e) => { if (e.message !== "unauthenticated") say(el, "bad", e.message); };
const kv = (rows) => h("dl", { class: "kv" }, rows.filter(Boolean).map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));
const section = (title, ...kids) => h("div", { class: "card" }, h("header", {}, h("h2", {}, tc(title))), h("div", { class: "body" }, ...kids));
const copyBtn = (getText) => h("button", { class: "btn small", type: "button", onclick: async (ev) => {
  try { await navigator.clipboard.writeText(getText()); ev.target.textContent = "Copied"; setTimeout(() => { ev.target.textContent = "Copy"; }, 1500); }
  catch (_) { ev.target.textContent = "Select and copy manually"; }
} }, "Copy");
// Any answer as plain text instead of JSON: a list of flat records is a table, a record is "name  value" lines, a nested one is indented.
function plainText(v) {
  const scalar = (x) => x == null || typeof x !== "object";
  const word = (k) => { k = String(k).replace(/[_-]+/g, " "); return k.charAt(0).toUpperCase() + k.slice(1); };
  const cell = (x) => (x == null ? "" : Array.isArray(x) ? x.map(cell).join(", ") : typeof x === "object" ? Object.entries(x).map((e) => e[0] + "=" + cell(e[1])).join(" ") : String(x));
  const table = (rows, cols) => {
    const grid = [cols.map(word)].concat(rows.map((r) => cols.map((c) => cell(r[c]))));
    const w = cols.map((_, i) => Math.max(...grid.map((r) => r[i].length)));
    return grid.map((r) => r.map((c, i) => c.padEnd(w[i])).join("  ").trimEnd()).join("\n");
  };
  const flat = (o) => o && typeof o === "object" && !Array.isArray(o) && Object.values(o).every((x) => scalar(x) || (Array.isArray(x) && x.every(scalar)));
  const ind = (t, p) => t.split("\n").map((l) => (l ? p + l : l)).join("\n");
  function go(x) {
    if (x == null) return "";
    if (scalar(x)) return String(x);
    if (Array.isArray(x)) {
      if (!x.length) return "None.";
      if (x.every(scalar)) return x.join("\n");
      if (x.every(flat)) {
        const cols = [];
        x.forEach((r) => Object.keys(r).forEach((k) => { if (!cols.includes(k)) cols.push(k); }));
        return table(x, cols);
      }
      return x.map(go).join("\n\n");
    }
    const keys = Object.keys(x).filter((k) => x[k] != null && x[k] !== "");
    if (!keys.length) return "None.";
    const w = Math.max(...keys.filter((k) => scalar(x[k]) || (Array.isArray(x[k]) && x[k].every(scalar))).map((k) => word(k).length), 0) + 2;
    return keys.map((k) => {
      const e = x[k];
      if (scalar(e) || (Array.isArray(e) && e.every(scalar))) return word(k).padEnd(w) + cell(e);
      return word(k) + "\n" + ind(go(e), "  ");
    }).join("\n");
  }
  return go(v);
}
// The small download icon on the cards of Monitor ▸ MCP and Monitor ▸ Node: the card's numbers as a CSV file, built in the
// browser from what the page already holds.  rows() runs at the click (the first row is the header).  A text cell that starts with
// = + - or @ is written with a leading apostrophe, so a spreadsheet cannot read a name that came from the network as a formula.
const csvCell = (v) => {
  if (v == null) return "";
  let s = String(v);
  if (typeof v !== "number" && /^[=+\-@\t\r]/.test(s)) s = "'" + s;
  return /[",\r\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s;
};
const csvIso = (sec) => new Date(sec * 1000).toISOString();
function saveCsv(name, rows) {
  const url = URL.createObjectURL(new Blob([rows.map((r) => r.map(csvCell).join(",")).join("\r\n") + "\r\n"], { type: "text/csv;charset=utf-8" }));
  const a = h("a", { href: url, download: name });
  document.body.append(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
function csvButton(title, rows) {
  const ns = "http://www.w3.org/2000/svg", svg = document.createElementNS(ns, "svg"), p = document.createElementNS(ns, "path");
  for (const [k, v] of Object.entries({ viewBox: "0 0 24 24", "aria-hidden": "true", fill: "none", stroke: "currentColor", "stroke-width": "2", "stroke-linecap": "round", "stroke-linejoin": "round" })) svg.setAttribute(k, v);
  p.setAttribute("d", "M12 3v12m0 0l-4.5-4.5M12 15l4.5-4.5M4 20h16");
  svg.append(p);
  const file = "filedir-" + title.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") + ".csv";
  return h("button", { type: "button", class: "btn small csv", title: "Download as CSV", "aria-label": "Download " + title + " as CSV", onclick: () => saveCsv(file, rows()) }, svg);
}
// Expiry warning under the tabs (certificate state is cheap to check once per login).
async function certBanner() {
  const slot = document.getElementById("banner");
  if (!slot) return;
  try {
    const c = (await api("GET", "/api/tls")).data;
    clear(slot);
    if (c.expired) slot.append(h("div", { class: "notice bad", role: "alert" }, "The GUI certificate has expired. Install a new one under Configure ▸ Web GUI."));
  } catch (_) { /* not critical */ }
}

// ── Anycast, tab strip shared by Monitor and Operate: BGP | OSPF (Configure builds its own) ──
function anycastTabs(key, label, panes) {
  const NAMES = ["BGP", "OSPF"];
  const buttons = NAMES.map((name, i) => h("button", { type: "button", role: "tab", class: "dtab", onclick: () => show(i) }, name));
  function show(i, focus) {
    state[key] = i;
    refreshHelp();
    panes.forEach((p, j) => { p.hidden = j !== i; });
    buttons.forEach((b, j) => { b.setAttribute("aria-selected", j === i ? "true" : "false"); b.tabIndex = j === i ? 0 : -1; b.classList.toggle("on", j === i); });
    if (focus) buttons[i].focus();
  }
  const strip = h("div", { class: "dtabs", role: "tablist", "aria-label": label }, buttons);
  strip.addEventListener("keydown", (e) => {
    const d = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!d) return;
    e.preventDefault();
    show((state[key] + d + NAMES.length) % NAMES.length, true);
  });
  show(state[key] >= 0 && state[key] < NAMES.length ? state[key] : 0);
  return strip;
}
const BOTH_BLOCKED = "BGP and OSPF are unavailable: DNSDirector is installed on this host.";

// ── charts that can be dragged through time ──────────────────────────────────
// chartPan lets the charts in root be dragged: right is earlier, left is forward again.  o: span() is the stretch shown, first() the
// oldest there is (0: not known), show(secs) writes the dates for a drag of so many seconds back, go(secs) is the end of one.  It
// answers with busy(): a drag is under way.  A chart takes part when it says how long it is (chartSpan); what moves in it are the
// groups made by chartWindow.  end() is called when a drag moved nothing.
const chartPan = (root, o) => {
  let pan = null;
  root.classList.add("chartpan");
  const move = (secs) => { for (const g of root.querySelectorAll("svg.qchart")) if (g.qsecs) for (const m of g.querySelectorAll(".qmove")) m.setAttribute("transform", "translate(" + ((g.qoff || 0) + secs) / g.qsecs * g.qwidth + " 0)"); };
  root.addEventListener("pointerdown", (e) => {
    const on1 = e.target.closest(".qhit, .qmove"), svg = on1 && on1.closest("svg.qchart"), hit = svg && svg.querySelector(".qhit");
    if (e.button || pan || !hit || !svg.qsecs || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    const s = o.span();
    if (!s || !(s.to > s.from)) return;
    const first = o.first(), perPx = svg.qsecs / (hit.getBoundingClientRect().width || 1), x = e.clientX, id = e.pointerId;
    const back = first ? Math.max(0, s.from - first) : 3650 * 86400, on = Math.max(0, Date.now() / 1000 - s.to);
    let secs = 0, moved = false;
    const drag = (ev) => {
      if (ev.pointerId !== id || (!moved && Math.abs(ev.clientX - x) < 5)) return;
      moved = true;
      document.documentElement.classList.add("qpanning");
      secs = Math.max(-on, Math.min(back, (ev.clientX - x) * perPx));
      move(secs); o.show(secs);
    };
    const end = (ev) => {
      if (ev.pointerId !== id) return;
      for (const [k, f] of [["pointermove", drag], ["pointerup", end], ["pointercancel", end]]) document.removeEventListener(k, f);
      document.documentElement.classList.remove("qpanning");
      pan = null;
      if (!root.isConnected) return;
      if (!moved) { o.end(); return; }
      const eat = (c) => { c.stopPropagation(); c.preventDefault(); };   // the click that ends a drag opens nothing
      window.addEventListener("click", eat, true); setTimeout(() => window.removeEventListener("click", eat, true), 0);
      if (!secs || ev.type === "pointercancel") { move(0); o.show(0); o.end(); return; }
      for (const g of root.querySelectorAll("svg.qchart")) g.qoff = (g.qoff || 0) + secs;   // they stay where they were let go until the new ones are there
      o.go(secs);
    };
    pan = { id };
    for (const [k, f] of [["pointermove", drag], ["pointerup", end], ["pointercancel", end]]) document.addEventListener(k, f);
  });
  return { busy: () => !!pan };
};
// chartWindow adds a part of a chart whose content moves with a drag, cut off at its sides, and answers with the group to draw in
const chartWindow = (svg, x, y, w, ht) => {
  const el = (tag, attrs) => { const e = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v); return e; };
  const g = el("g", { class: "qmove" }), box = el("svg", { x, y, width: w, height: ht, viewBox: [x, y, w, ht].join(" ") });
  box.append(g); svg.append(box);
  return g;
};
// chartSpan says how many seconds the width of a chart's plot stands for (0: it cannot be dragged)
const chartSpan = (svg, secs, width) => { if (secs > 0) { svg.qsecs = secs; svg.qwidth = width; svg.classList.add("qpan"); } };
const spanText = (s) => {
  const a = new Date(s.from * 1000), b = new Date(s.to * 1000);
  const day = (d) => d.toLocaleDateString([], { year: "numeric", month: "short", day: "numeric" });
  if (s.to - s.from > 2 * 86400) return day(a) + " – " + day(b);
  const hm = (d) => d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  return day(a) + " " + hm(a) + " – " + (day(a) === day(b) ? "" : day(b) + " ") + hm(b);
};
// dragRange is the time range of a page with draggable charts: the stretch a drag moved to (instead of the one up to now), its dates and
// the way back to now (the element .at, beside the range).  o: secs() is the length of the range picked (0: it cannot be moved), base()
// a picked stretch that does not end now, else null; custom() the two date fields when they are what is picked, else null; snap(s) a
// stretch as the page can show it; load() asks for the page's numbers again; now() goes back to the present.
const dragRange = (o) => {
  let moved = null, oldest = 0, start = null, waiting = false, missed = false;
  const pans = [], at = h("span", { class: "rangeat" });
  const now = () => Math.floor(Date.now() / 1000);
  const field = (sec) => { const d = new Date(sec * 1000); return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); };
  const custom = () => (o.custom && o.custom()) || null;
  const busy = () => pans.some((p) => p.busy());
  const shown = () => {
    const c = custom();
    if (c) return { from: Math.floor(new Date(c[0].value) / 1000), to: Math.floor(new Date(c[1].value) / 1000) };
    return moved || (o.base && o.base()) || (o.secs() ? { from: now() - o.secs(), to: now() } : null);
  };
  const write = (s) => at.replaceChildren(...(s ? [h("span", {}, spanText(s)), h("a", { href: "#", onclick: (e) => { e.preventDefault(); moved = null; write(null); o.now(); } }, "Now")] : []));
  const by = (secs) => { const s = { from: Math.round(start.from - secs), to: Math.round(start.to - secs) }; return o.snap && !custom() ? o.snap(s) : s; };
  return {
    at,
    moved: () => moved,
    // draw() before the numbers of a page are drawn: false while a drag is under way (they are asked for again after it)
    draw: () => { waiting = false; missed = busy(); return !missed; },
    hold: () => busy() || waiting,   // the charts are not where their numbers say: nothing draws them again from the old ones
    first: (sec) => { oldest = sec || 0; },   // the oldest there is; not known: no further back than what is shown
    reset: () => { moved = null; write(null); },
    attach: (root) => {
      pans.push(chartPan(root, {
        span: () => (start = shown()), first: () => (typeof oldest === "function" ? oldest() : oldest) || start.from,
        show: (secs) => { const c = custom(); if (c) { const s = by(secs); c[0].value = field(s.from); c[1].value = field(s.to); } else write(secs ? by(secs) : moved); },
        end: () => { if (missed) { missed = false; o.load(); } },
        go: (secs) => {
          if (!custom()) { const s = by(secs); moved = s.to >= Date.now() / 1000 - (s.to - s.from) / 200 ? null : s; write(moved); }
          waiting = true; missed = false; o.load();
        } }));
    },
  };
};
