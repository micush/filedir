"use strict";
// FileDirector web GUI: the files_status page.

// ── Files, Monitor  (API: GET /api/files/status) ─────────────────────────────────
// How syncing is going: every node's folders, what each holds, when it was last scanned and when it last synced with each other node.
VIEWS.files_status = (() => {
  let box, topBox, topSig = "", rep, repCard, disk, diskCard, status, seq = 0;
  const count = (v) => (Number(v) || 0).toLocaleString();
  const size = (n) => (n >= 1073741824 ? (n / 1073741824).toFixed(1) + " GB" : n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : n >= 1024 ? (n / 1024).toFixed(1) + " kB" : n + " B");
  const ago = (u) => { if (!u) return "never"; const s = Math.max(0, Math.floor(Date.now() / 1000 - u)); return s < 90 ? s + " s ago" : s < 5400 ? Math.round(s / 60) + " min ago" : s < 172800 ? Math.round(s / 3600) + " h ago" : Math.round(s / 86400) + " d ago"; };
  // one folder of one node: in step with the others when every sync with a peer was lately and clean
  const syncWord = (f, peers) => {
    if (f.paused) return [h("span", { class: "pill tiny" }, "paused")];
    if (f.error) return [h("span", { class: "pill bad tiny" }, "problem"), " ", h("span", { class: "wraptext" }, f.error)];
    const ps = f.peers || [], bad = ps.filter((p) => p.error), stale = ps.filter((p) => !p.error && Date.now() / 1000 - p.at > 120);
    if (bad.length) return [h("span", { class: "pill bad tiny" }, "error"), " ", h("span", { class: "wraptext" }, bad[0].error)];
    if (stale.length) return [h("span", { class: "pill tiny" }, "behind"), " last asked " + ago(Math.min(...stale.map((p) => p.at)))];
    const moving = ps.some((p) => p.moved > 0 && Date.now() / 1000 - p.at < 30);
    return [h("span", { class: "pill ok tiny" }, moving ? "syncing" : "in step"), ps.length ? " with " + ps.length + " node" + (ps.length === 1 ? "" : "s") : (peers ? "" : " (single node)")];
  };
  // a link between two nodes for one folder, as one small cell
  const linkCell = (p) => {
    if (!p) return h("span", { class: "muted" }, "–");
    const late = Date.now() / 1000 - p.at > 120, moving = p.moved > 0 && Date.now() / 1000 - p.at < 30;
    const cls = p.error ? "bad" : late ? "" : "ok", word = p.error ? "error" : late ? "behind" : moving ? "moving " + count(p.moved) : "in step";
    return h("span", { class: "pill tiny " + cls, title: p.error ? p.error : "asked " + ago(p.at) + (p.moved ? "; took " + count(p.moved) + " change" + (p.moved === 1 ? "" : "s") + " last time" : "") }, word);
  };
  // what moves between the nodes: who is in step with whom, and the big files on their way
  function replication(nodes) {
    const names = nodes.map((n) => n.name || n.node), ids = [...new Set(nodes.flatMap((n) => n.folders.map((f) => f.id)))];
    const out = [];
    for (const id of ids) {
      const rows = nodes.map((n) => ({ n, f: n.folders.find((x) => x.id === id) })).filter((x) => x.f);
      if (rows.length < 2) continue;
      out.push(h("h3", {}, id === "/" ? "/ (root)" : id),
        h("div", { class: "scroll" }, h("table", { class: "fstat repl" },
          h("thead", {}, h("tr", {}, [h("th", {}, "This node asks")].concat(rows.map((x) => h("th", { class: "ctr" }, x.n.name || x.n.node))))),
          h("tbody", {}, rows.map((x) => h("tr", {}, [h("td", {}, x.n.name || x.n.node)].concat(rows.map((y) => h("td", { class: "ctr" },
            x.n.node === y.n.node ? h("span", { class: "muted" }, "–") : linkCell((x.f.peers || []).find((p) => p.node === y.n.node)))))))))));
      const act = rows.flatMap((x) => (x.f.active || []).map((t) => ({ node: x.n.name || x.n.node, t })));
      if (act.length) {
        out.push(h("table", { class: "fstat xfer" }, h("thead", {}, h("tr", {}, ["Pulling to", "File", "Size", "Done"].map((t, i) => h("th", { class: i === 2 ? "num" : "" }, t)))),
          h("tbody", {}, act.map(({ node, t }) => { const pc = t.blocks ? Math.round(100 * t.done / t.blocks) : 0;
            return h("tr", {}, h("td", {}, node), h("td", { class: "mono", title: t.name }, t.name), h("td", { class: "num" }, size(t.size)),
              h("td", {}, h("span", { class: "xbar", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": "100", "aria-valuenow": String(pc) }, h("i", { style: "width:" + pc + "%" })), " " + pc + "%")); }))));
      } else out.push(h("p", { class: "muted" }, "No large file is on its way."));
    }
    return out;
  }
  // used and free space of the disks that hold the folders: one pie for each disk of each node (what the folders on it hold, what else is
  // on it, what is free)
  // a red x at the Trash of a pie: it asks, and empties the trash of the folders on that disk of that node (through that node)
  let shownNodes = [];   // the nodes of the last status, for "all nodes" in the empty-trash question
  function emptyTrashOf(n, d) {
    const nameOf = (x) => x.name || x.node, who = nameOf(n);
    const callOn = (x, method, path, body) => { const meta = state.nodes.find((m) => m.node_id === x.node); return !meta || meta.self ? api(method, path, body, true) : api(method, "/api/proxy?node=" + encodeURIComponent(meta.addr) + "&path=" + encodeURIComponent(path), body, true); };
    const others = shownNodes.filter((x) => x.node !== n.node && x.folders.some((f) => (f.trash_bytes || 0) > 0));   // the other nodes that have a trash
    const dlg = h("dialog", { class: "cv-dialog", "aria-label": "Empty the trash on " + who });
    const err = h("div", { class: "notice bad hidden", role: "alert" });
    const buttons = [];
    const run = (btn, label, targets) => async () => {
      buttons.forEach((b) => { b.disabled = true; }); btn.textContent = "Working…"; err.classList.add("hidden");
      const bad = [];
      for (const t of targets) for (const id of t.ids) { try { await callOn(t.n, "POST", "/api/files/trash/empty", { folder: id }); } catch (e) { bad.push(nameOf(t.n) + " " + id + ": " + e.message); } }
      if (!bad.length) { dlg.close(); load(); return; }
      buttons.forEach((b) => { b.disabled = false; }); btn.textContent = label; err.textContent = bad.join("\n"); err.classList.remove("hidden"); load();
    };
    const mine = { n, ids: d.ids };
    const go = h("button", { type: "button", class: "btn danger" }, others.length ? "This node" : "Empty trash");
    go.onclick = run(go, go.textContent, [mine]);
    buttons.push(go);
    let all = null;
    if (others.length) {
      const targets = [mine].concat(others.map((x) => ({ n: x, ids: x.folders.filter((f) => (f.trash_bytes || 0) > 0).map((f) => f.id) })));
      all = h("button", { type: "button", class: "btn danger" }, "All nodes");
      all.onclick = run(all, all.textContent, targets); buttons.push(all);
    }
    dlg.append(h("h2", {}, others.length ? "Empty the trash on this node, or on all nodes?" : "Empty the trash on " + who + "?"),
      h("p", { class: "pre-line" }, "The trash of " + (d.ids.length === 1 ? "the folder " : "the folders ") + d.ids.map((id) => (id === "/" ? "/ (root)" : id)).join(", ") + " on " + who + " holds " + size(d.trash) + ". It is deleted for good and cannot be got back."
        + (others.length ? " “All nodes” also empties the trash on " + others.map(nameOf).join(", ") + "." : " The other nodes keep their own trash.")),
      err, h("div", { class: "toolbar" }, h("button", { type: "button", class: "btn", onclick: () => dlg.close() }, "Cancel"), go, all));
    dlg.addEventListener("close", () => dlg.remove());
    document.body.append(dlg); dlg.showModal(); (all || go).blur(); go.focus();
  }
  // What replication moved, per node: the Mbit/s this node received from the others (blue) and sent to them (orange), over the
  // half hour the node has kept (traffic in the status: a sample every 5 s).  Drawn like the pies: fixed colours, one chart for each node.
  function trafficCharts(nodes) {
    const NS = "http://www.w3.org/2000/svg", out = [];
    const sv = (tag, attrs, ...kids) => { const el = document.createElementNS(NS, tag); for (const [k, v] of Object.entries(attrs || {})) if (v != null) el.setAttribute(k, v); for (const x of kids) if (x) el.append(x); return el; };
    const rate = (v) => { const m = v / 1e6; return (m >= 10 ? m.toFixed(0) : m >= 1 ? m.toFixed(1) : m.toFixed(2)) + " Mbps"; };   // v is in bits a second
    for (const n of nodes) {
      const pts = (n.traffic || []).map((p) => ({ t: p.t, rx: p.rx * 8, tx: p.tx * 8 }));   // bytes a second in the status, bits a second here
      if (pts.length < 2) continue;
      const name = n.name || n.node;
      const peak = Math.max(1e5, ...pts.map((p) => Math.max(p.rx, p.tx)));
      const step = 10 ** Math.floor(Math.log10(peak)), max = [1, 2, 5, 10].map((m) => m * step).find((m) => m >= peak);
      const W = 560, H = 130, L = 64, R = 10, T = 8, B = 20, pw = W - L - R, ph = H - T - B;
      const t0 = pts[0].t, t1 = pts[pts.length - 1].t, span = Math.max(1, t1 - t0);
      const x = (t) => L + (pw * (t - t0)) / span, y = (v) => T + ph - (ph * Math.min(v, max)) / max;
      const svg = sv("svg", { class: "traffic", viewBox: "0 0 " + W + " " + H, role: "img",
        "aria-label": "Replication traffic of " + name + " over the last " + Math.max(1, Math.round(span / 60)) + " minutes: now receiving " + rate(pts[pts.length - 1].rx) + ", sending " + rate(pts[pts.length - 1].tx) });
      for (let g = 0; g <= 2; g++) { const v = (max * g) / 2; svg.append(sv("line", { class: "qgrid", x1: L, x2: W - R, y1: y(v), y2: y(v) }), sv("text", { class: "qax", x: L - 6, y: y(v) + 4, "text-anchor": "end" }, rate(v))); }
      svg.append(sv("text", { class: "qax", x: L, y: H - 5, "text-anchor": "start" }, Math.max(1, Math.round(span / 60)) + " min ago"), sv("text", { class: "qax", x: W - R, y: H - 5, "text-anchor": "end" }, "now"));
      for (const [key, col, label] of [["rx", "#4f86f7", "Received"], ["tx", "#f09a2a", "Sent"]]) {
        const d = pts.map((p, i) => (i ? "L" : "M") + x(p.t).toFixed(1) + "," + y(p[key]).toFixed(1)).join("");
        svg.append(sv("path", { d: d + "L" + x(t1).toFixed(1) + "," + y(0) + "L" + x(t0).toFixed(1) + "," + y(0) + "Z", fill: col, "fill-opacity": "0.18", stroke: "none" }),
          sv("path", { d, fill: "none", stroke: col, "stroke-width": "1.5", "stroke-linejoin": "round" }, sv("title", {}, label)));
      }
      const last = pts[pts.length - 1];
      out.push(h("div", { class: "traffic-node" }, h("div", { class: "disk-title" }, name),
        h("div", { class: "muted" }, h("span", { class: "disk-key k-rx" }), " Received " + rate(last.rx) + "  ", h("span", { class: "disk-key k-tx" }), " Sent " + rate(last.tx)), svg));
    }
    return out;
  }
  // Speed test: one node sends and another receives (and does the work): the data over the file channel with nothing else in the way,
  // how fast the receiver hashes and writes, and all of it together as a replication does it.  The test is run on the receiver.
  let speed, speedCard, speedRes = null, speedBusy = false, speedFrom = null, speedTo = null, speedKey = null;
  const targetId = () => { const m = state.target ? state.nodes.find((n) => n.addr === state.target) : state.nodes.find((n) => n.self); return m ? m.node_id : null; };
  // The nodes the card offers are the ones the last statuses named, and a node stays in the list for three minutes after the last one that
  // named it: a node that is busy (with the test itself, or an upload) may miss a status, and the card was gone until it answered again.
  const speedKnown = new Map();
  const knownNodes = () => [...speedKnown.values()].sort((x, y) => (x.name || x.node).localeCompare(y.name || y.node, undefined, { numeric: true, sensitivity: "base" }));
  function drawSpeed() {
    const nodes = knownNodes(), ids = nodes.map((n) => n.node);
    speedCard.hidden = false;   // always there: a card that comes and goes is worse than one that says what it needs
    if (nodes.length < 2 || !nodes.some((n) => n.folders.length)) { speed.replaceChildren(h("div", { class: "muted" }, "The speed test needs two nodes that share a folder.")); return; }
    const nameOf = (id) => { const n = nodes.find((x) => x.node === id); return n ? n.name || n.node : id || "this node"; };
    if (!ids.includes(speedTo)) speedTo = ids.includes(targetId()) ? targetId() : ids[0];
    if (!ids.includes(speedFrom) || speedFrom === speedTo) speedFrom = ids.find((i) => i !== speedTo);
    const ro = !!(state.session && state.session.read_only);
    const NS = "http://www.w3.org/2000/svg";
    const bar = (frac, cls) => {
      const sv = document.createElementNS(NS, "svg"), r = document.createElementNS(NS, "rect");
      for (const [k, v] of Object.entries({ class: "sp-bar", viewBox: "0 0 100 1", preserveAspectRatio: "none", "aria-hidden": "true" })) sv.setAttribute(k, v);
      for (const [k, v] of Object.entries({ width: Math.max(frac * 100, 1), height: 1, class: cls })) r.setAttribute(k, v);
      sv.append(r); return sv;
    };
    const num = (v) => Math.round(v).toLocaleString();
    const rate = (v) => v >= 1000 ? [(v / 1000).toFixed(2), "Gbps"] : [num(v), "Mbps"];
    const pick = (label, val, set) => h("div", { class: "sp-pick" }, h("label", {}, label),
      h("select", { disabled: speedBusy, onchange: (e) => { set(e.target.value); drawSpeed(); } }, nodes.map((n) => h("option", { value: n.node, selected: n.node === val }, nameOf(n.node)))));
    const run = async () => {
      if (speedBusy || speedFrom === speedTo) return;
      const from = speedFrom, to = speedTo, t0 = Date.now(), dst = state.nodes.find((n) => n.node_id === to), path = "/api/files/speedtest";
      const url = !dst || dst.self ? path : "/api/proxy?node=" + encodeURIComponent(dst.addr) + "&path=" + encodeURIComponent(path);
      speedBusy = true; speedRes = null; drawSpeed();
      try { speedRes = { from, to, ...(await api("POST", url, { mb: 512, from }, true)).data }; } catch (err) { speedRes = { from, to, error: err.message }; }
      speedRes.secs = (Date.now() - t0) / 1000; speedRes.at = new Date();
      speedBusy = false; drawSpeed();
    };
    const swap = () => { if (speedBusy) return; [speedFrom, speedTo] = [speedTo, speedFrom]; drawSpeed(); };
    const tip = "Sends data from the first node to the second, which hashes it and writes it to its disk as a replication does. About half a gigabyte goes over the channel alone, then two gigabytes the whole way.";
    const controls = h("div", { class: "sp-controls" },
      pick("From (sends)", speedFrom, (v) => { speedFrom = v; if (v === speedTo) speedTo = ids.find((i) => i !== v); }),
      h("button", { type: "button", class: "btn sp-swap", "aria-label": "Swap the two nodes", title: "Swap the two nodes", disabled: speedBusy, onclick: swap }, "⇄"),
      pick("To (receives, and does the work)", speedTo, (v) => { speedTo = v; if (v === speedFrom) speedFrom = ids.find((i) => i !== v); }),
      h("button", { type: "button", class: "btn primary sp-go", title: ro ? "A read-only account cannot run the test" : tip, disabled: speedBusy || ro, onclick: run }, speedBusy ? "Testing…" : "Test"));
    const out = [controls];
    const r = speedRes && speedRes.from === speedFrom && speedRes.to === speedTo ? speedRes : null;
    const p = r && r.peers && r.peers[0];
    if (speedBusy) out.push(h("div", { class: "muted sp-note", role: "status" }, "Testing " + nameOf(speedFrom) + " to " + nameOf(speedTo) + ": a few seconds over the channel, then about two gigabytes the whole way."));
    else if (r && (r.error || !p || p.error)) out.push(h("div", { class: "notice bad" }, r.error || (p && p.error) || "No answer from " + nameOf(speedFrom)));
    else if (r) {
      const to = nameOf(r.to), from = nameOf(r.from);
      const ch = p.mbit, hs = r.hash.blake3_mbs * 8, dk = r.disk.error ? 0 : r.disk.write_mbs * 8, all = p.full_error ? 0 : p.full_mbit;
      const stages = [["channel", ch], ["hash", hs], ["disk", dk]].filter((x) => x[1] > 0);
      const limit = stages.slice().sort((x, y) => x[1] - y[1])[0][0];
      const max = Math.max(ch, hs, dk, all, 1), [hv, hu] = rate(all || ch);
      let title, body;
      if (limit === "disk") { title = "The disk on " + to + " is the limit"; body = "It takes " + num(r.disk.write_mbs) + " MB/s once its memory is full." + (ch >= dk * 1.5 ? " The network could carry " + (ch / dk).toFixed(1) + " times that." : ""); }
      else if (limit === "hash") { title = "The hash on " + to + " is the limit"; body = "One core hashes " + num(r.hash.blake3_mbs) + " MB/s. A replication uses every core, so it may do better."; }
      else { title = "The network between " + from + " and " + to + " is the limit"; body = "Data crosses it at " + num(ch) + " Mbps with nothing else in the way."; }
      const row = (name, v, unit, cls, note, tag) => h("div", { class: "sp-row" },
        h("div", { class: "sp-head" }, h("span", { class: "sp-name" }, name, tag ? h("span", { class: "sp-tag" }, "Limit") : null), h("span", {}, h("b", { class: tag ? "sp-warn" : "" }, num(v)), " ", h("span", { class: "muted" }, unit))),
        bar(v / max, cls), h("div", { class: "muted sp-sub" }, note));
      out.push(h("div", { class: "sp-top" },
        h("div", {}, h("div", { class: "muted" }, p.full_error ? "Over the channel, " + from + " to " + to : "Whole path, " + from + " to " + to), h("div", { class: "sp-big" }, hv, h("span", { class: "muted" }, " " + hu))),
        h("div", { class: "sp-limit" }, h("div", { class: "sp-lt" }, title), h("div", {}, body))));
      out.push(h("div", { class: "sp-rows" },
        row("Channel", ch, "Mbps", "sp-ch", "Signed and encrypted, 16 streams, nothing written or checked.", limit === "channel"),
        row("Hash", hs, "Mbps (" + num(r.hash.blake3_mbs) + " MB/s)", "sp-hs", "BLAKE3 on one core of " + to + ". SHA-256 would give " + num(r.hash.sha256_mbs) + " MB/s.", limit === "hash"),
        r.disk.error ? h("div", { class: "notice bad" }, "Disk of " + to + ": " + r.disk.error)
          : row("Disk write", dk, "Mbps (" + num(r.disk.write_mbs) + " MB/s)", "sp-dk", "Written to " + r.disk.folder + " on " + to + " and synced to the disk.", limit === "disk"),
        p.full_error ? h("div", { class: "notice bad" }, "The whole path: " + p.full_error) : h("div", { class: "sp-all" }, row("All of it together", all, "Mbps", "sp-all", "Channel, hash and disk at once, as a replication does it."))));
      out.push(h("div", { class: "muted sp-foot" }, h("span", {}, "Took " + Math.round(r.secs) + " s"), h("span", {}, "Tested " + r.at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }))));
    }
    speed.replaceChildren(...out);
  }
  function diskPies(nodes) {
    const NS = "http://www.w3.org/2000/svg", out = [];
    const sv = (tag, attrs, ...kids) => { const el = document.createElementNS(NS, tag); for (const [k, v] of Object.entries(attrs || {})) if (v != null) el.setAttribute(k, v); for (const x of kids) if (x) el.append(x); return el; };
    const byName = (x) => x.name || x.node;
    for (const n of nodes.slice().sort((x, y) => byName(x).localeCompare(byName(y), undefined, { numeric: true, sensitivity: "base" }))) {   // by node name
      const disks = new Map();
      for (const f of n.folders) {
        if (!f.disk_id) continue;
        const d = disks.get(f.disk_id) || { used: f.disk_used || 0, free: f.disk_free || 0, mine: 0, trash: 0, ids: [] };
        d.mine += f.bytes || 0; d.trash += f.trash_bytes || 0; d.ids.push(f.id); disks.set(f.disk_id, d);
      }
      for (const d of disks.values()) {
        const total = d.used + d.free; if (!total) continue;
        const mine = Math.min(d.mine, d.used), trash = Math.min(d.trash, d.used - mine), other = d.used - mine - trash;   // the trash is in the folders' directories, and not in the index
        const parts = [["Synced folders", mine, "#7fa8ff", "k-mine"], ["Trash", trash, "#c8a2ff", "k-trash"], ["Other files", other, "#f5c565", "k-other"], ["Free", d.free, "#62dba5", "k-free"]];
        const R = 60, C = 64;
        let a0 = -Math.PI / 2;
        const slices = parts.filter((x) => x[1] > 0).map(([name, v, col]) => {
          const fr = v / total;
          if (fr >= 0.9999) return sv("circle", { cx: C, cy: C, r: R, fill: col, stroke: "var(--border)" });
          const a1 = a0 + fr * 2 * Math.PI, big = fr > 0.5 ? 1 : 0;
          const path = "M" + C + "," + C + " L" + (C + R * Math.cos(a0)).toFixed(2) + "," + (C + R * Math.sin(a0)).toFixed(2) + " A" + R + "," + R + " 0 " + big + " 1 " + (C + R * Math.cos(a1)).toFixed(2) + "," + (C + R * Math.sin(a1)).toFixed(2) + " Z";
          a0 = a1;
          return sv("path", { d: path, fill: col, stroke: "var(--border)", "stroke-width": "1" }, sv("title", {}, name + ": " + size(v)));
        });
        const pct = (v) => (v * 100 / total).toFixed(v * 100 / total < 10 ? 1 : 0) + "%";
        const svg = sv("svg", { viewBox: "0 0 128 128", width: "128", height: "128", role: "img", "aria-label": "Disk of " + (n.name || n.node) + ": " + size(d.used) + " used of " + size(total) + ", " + size(d.free) + " free" }, ...slices);
        const legend = h("table", { class: "fstat disk-legend" }, h("tbody", {}, parts.map(([name, v, col, cls]) => h("tr", {},
          h("td", {}, h("span", { class: "disk-key " + cls }), " " + name), h("td", { class: "num" }, size(v)), h("td", { class: "num" }, pct(v)),
          cls === "k-trash" && v > 0 && !(state.session && state.session.read_only) ? h("td", {}, h("button", { type: "button", class: "stop", title: "Empty the trash on " + (n.name || n.node), "aria-label": "Empty the trash on " + (n.name || n.node), onclick: () => emptyTrashOf(n, d) }, "✕")) : null))));
        out.push(h("div", { class: "disk" }, svg, h("div", {}, h("div", { class: "disk-title" }, (n.name || n.node) + (d.ids.length ? ": " + d.ids.join(", ") : "")),
          h("div", { class: "muted" }, size(d.used) + " used of " + size(total)), legend)));
      }
    }
    return out;
  }
  // partial: r holds this node only (status?local=1), drawn at once while the other nodes are still being asked, so the page is never
  // blank while a far node is slow to answer; the full status replaces it when it comes
  function draw(r, partial) {
    clear(box);
    const nodeName = (x) => x.name || x.node;   // every card lists the nodes by name
    const nodes = (r.nodes || []).slice().sort((x, y) => nodeName(x).localeCompare(nodeName(y), undefined, { numeric: true, sensitivity: "base" }));
    shownNodes = nodes;
    const now = Date.now();
    if (partial) { if (speedKey === null) speed.replaceChildren(h("div", { class: "muted" }, "Asking the other nodes…")); }
    else {
      for (const n of nodes) speedKnown.set(n.node, { node: n.node, name: n.name, folders: n.folders, seen: now });
      for (const [k, v] of speedKnown) if (now - v.seen > 180000) speedKnown.delete(k);
      const key = knownNodes().map((n) => n.node + (n.name || "") + n.folders.length).join("|");
      if (key !== speedKey) { speedKey = key; drawSpeed(); }   // not every poll: a menu that is open would close
    }
    // the top: how many folders are in step; redrawn only when a number changed, as a new hero would replay the ring's sweep on every poll
    {
      const fl = nodes.flatMap((n) => n.folders.map((f) => ({ f, n })));
      const bad = fl.filter(({ f }) => f.error || (f.peers || []).some((p) => p.error)).length;
      const behind = fl.filter(({ f }) => !f.error && !f.paused && (f.peers || []).some((p) => !p.error && now / 1000 - p.at > 120) && !(f.peers || []).some((p) => p.error)).length;
      const paused = fl.filter(({ f }) => f.paused).length, ok = fl.length - bad - behind - paused;
      const nFiles = fl.reduce((a, { f }) => a + (Number(f.files) || 0), 0), nConf = fl.reduce((a, { f }) => a + (Number(f.conflicts) || 0), 0);
      const sig = JSON.stringify([nodes.length, fl.length, bad, behind, paused, nFiles, nConf, !!partial]);
      if (sig !== topSig) {
        topSig = sig;
        const tone = !fl.length ? "idle" : bad ? "bad" : behind ? "warn" : "ok";
        clear(topBox).append(!fl.length ? "" : KIT.top(
          KIT.hero({ score: fl.length ? ok / fl.length : 1, tone, text: ok + "/" + fl.length, cap: "in step",
            head: bad ? bad + (bad === 1 ? " folder has a problem" : " folders have a problem") : behind ? behind + (behind === 1 ? " folder is behind" : " folders are behind") : "Every folder is in step",
            sub: nodes.length + (nodes.length === 1 ? " node" : " nodes") + (paused ? " · " + paused + " paused" : "") }),
          KIT.tiles([
            { tone: "t1", icon: "nodes", label: "Nodes", value: String(nodes.length), sub: partial ? "asking the others…" : "answering" },
            { tone: "t3", icon: "flow", label: "Folders", value: String(fl.length), sub: paused ? paused + " paused" : "all syncing" },
            { tone: "t7", icon: "dev", label: "Files", value: count(nFiles), sub: "in all folders" },
            { tone: nConf ? "warn" : "ok", icon: nConf ? "warn" : "ok", label: "Conflicts", value: count(nConf), sub: nConf ? "need a decision" : "none" }])));
      }
    }
    const pies = diskPies(nodes); diskCard.hidden = !pies.length; disk.replaceChildren(...pies);
    if (!nodes.some((n) => n.folders.length)) { box.append(h("div", { class: "empty" }, "No folders are set up. Add one under Configure ▸ Public Folders.")); }
    else {
      // one table for every node, so the columns line up from node to node
      const rows = [];
      for (const n of nodes) {
        if (!n.folders.length) continue;
        rows.push(h("tr", { class: "grp" }, h("th", { colspan: "7", scope: "colgroup" }, (n.name || n.node) + (n.addr ? " (" + n.addr + ")" : ""))));
        for (const f of n.folders) rows.push(h("tr", { tabindex: "0", "aria-label": (n.name || n.node) + " " + f.id,
          oncontextmenu: rowMenu([["Open in Files", () => { state.prefill.files = f.id; selectTab("files"); }], ["Copy path", () => { try { navigator.clipboard.writeText(f.path); } catch (_) { /* not allowed */ } }]]) },
          h("td", {}, f.id), h("td", { class: "mono", title: f.path }, f.path), h("td", { class: "num" }, count(f.files)), h("td", { class: "num" }, count(f.dirs)),
          h("td", { class: "num" }, f.conflicts ? count(f.conflicts) : ""), h("td", {}, ago(f.scanned)), h("td", {}, syncWord(f, partial || nodes.length > 1))));
      }
      box.append(h("div", { class: "scroll" }, h("table", { class: "fstat" },
        h("thead", {}, h("tr", {}, ["Folder", "Path", "Files", "Folders", "Conflicts", "Scanned", "Sync"].map((t, i) => h("th", { class: i >= 2 && i <= 4 ? "num" : "" }, t)))),
        h("tbody", {}, rows))));
    }
    for (const e of r.node_errors || []) box.append(h("div", { class: "bad-text" }, "Node " + e.node + " did not answer: " + e.error));
    if (partial) return;   // replication needs every node: keep what the last full status showed
    if (nodes.length > 1 && nodes.some((n) => n.folders.length)) { const tc = trafficCharts(nodes); rep.replaceChildren(...replication(nodes), ...(tc.length ? [h("div", { class: "traffic-row" }, tc)] : [])); repCard.hidden = false; } else { rep.replaceChildren(); repCard.hidden = true; }
  }
  let full = false;   // a full status (every node) has been drawn since the page was opened
  async function load() {
    const my = ++seq;
    if (!full) {   // this node's own part first: it needs no other node, so it comes at once
      api("GET", "/api/files/status?local=1").then((x) => { if (my === seq && !full) draw(x.data, true); }).catch(() => { /* the full status says why */ });
    }
    try { const r = (await api("GET", "/api/files/status")).data; if (my === seq) { full = true; clear(status); const sx = [...box.querySelectorAll(".scroll")].map((el) => el.scrollLeft); draw(r); box.querySelectorAll(".scroll").forEach((el, i) => { el.scrollLeft = sx[i] || 0; }); } } catch (e) { fail(status)(e); }   // the page is redrawn every few seconds: a table that was scrolled stays where it was
  }
  return {
    mount(main) { topBox = h("div", {}); topSig = ""; speedKey = null; full = false; status = h("div", { "aria-live": "polite" }); box = h("div", {}); rep = h("div", {}); speed = h("div", { class: "speedtest" }); repCard = section("Replication", rep); speedCard = section("Speed test", speed); repCard.hidden = true; disk = h("div", { class: "disks" }); diskCard = section("Disk space", disk); diskCard.hidden = true; main.append(status, topBox, section("Files", box), diskCard, repCard, speedCard); load(); },
    async poll() { await load(); },
    poll_ms: 5000,
  };
})();
