"use strict";
// FileDirector web GUI: the private folders page.  There are no buttons: a limit is saved as its field is left.

VIEWS.private = (() => {
  let status, table, defIn, ignIn, dirIn, dirNote, onIn, limits, data = { on: true, default_gb: 10, folders: [] };
  const size = (n) => (n >= 1073741824 ? (n / 1073741824).toFixed(1) + " GB" : n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : n >= 1024 ? (n / 1024).toFixed(1) + " kB" : n + " B");
  const KINDS = { local: "Local", ad: "AD", sso: "SSO" };

  // change writes the limits into the configuration as it is now, so nothing else that was changed meanwhile is undone
  async function change(edit) {
    try {
      const now = await api("GET", "/api/config");
      const cfg = now.config, set = cfg.settings = cfg.settings || {}, files = set.files = set.files || {};
      edit(files);
      const r = await api("PUT", "/api/config", { config: cfg, base: now.base });
      state.cfg = r.config; state.cfgBase = r.base;
      clear(status);
    } catch (e) { fail(status)(e); }
    await load();
  }

  // a field holds a whole number of GB, or nothing for the default
  function field(value, label, placeholder, save) {
    const el = h("input", { type: "number", min: "1", max: "1048576", step: "1", value: value || "", placeholder: placeholder || "", "aria-label": label, class: "gb" });
    el.addEventListener("change", () => {
      const v = el.value.trim();
      if (v && !/^[0-9]+$/.test(v) || v && (+v < 1 || +v > 1048576) || el.validity.badInput) { say(status, "bad", "A limit is a whole number of GB, 1 or more."); return; }
      save(v ? +v : 0);
    });
    el.addEventListener("keydown", (e) => { if (e.key === "Enter") el.blur(); });
    return el;
  }

  // names or patterns left out, separated by commas, as under Public Folders
  function patterns(value, label, placeholder, save) {
    const el = h("input", { type: "text", class: "ignore", value: (value || []).join(", "), placeholder, "aria-label": label, spellcheck: "false" });
    el.addEventListener("change", () => save(el.value.split(",").map((x) => x.trim()).filter(Boolean)));
    el.addEventListener("keydown", (e) => { if (e.key === "Enter") el.blur(); });
    return el;
  }

  // the patterns of one folder, or of all of them (key ""); none takes them away
  const setIgnore = (key, list) => change((files) => {
    const all = Object.assign({}, files.private_ignore);
    if (list.length) all[key] = list; else delete all[key];
    if (Object.keys(all).length) files.private_ignore = all; else delete files.private_ignore;
  });

  const setOn = () => {
    const on = onIn.checked;
    change((files) => { if (on) delete files.private_off; else files.private_off = true; });
  };
  const setDir = () => {
    const v = dirIn.value.trim();
    change((files) => { if (v) files.private_dir = v; else delete files.private_dir; });
  };
  const setDefault = (n) => change((files) => { if (n && n !== 10) files.private_gb = n; else delete files.private_gb; });
  const setOwn = (key, n) => change((files) => {
    const own = Object.assign({}, files.private_limits);
    if (n) own[key] = n; else delete own[key];
    if (Object.keys(own).length) files.private_limits = own; else delete files.private_limits;
  });

  function remove(f) {
    if (!confirm("Delete the private folder of " + f.user + "?\n\nIts files and trash are removed from every node. This cannot be undone.")) return;
    change((files) => {
      const gone = Object.assign({}, files.private_deleted);
      gone[f.key] = Math.max(Math.floor(Date.now() / 1000), (gone[f.key] || 0) + 1);
      files.private_deleted = gone;
      if (files.private_limits) delete files.private_limits[f.key];
      if (files.private_ignore) delete files.private_ignore[f.key];
    });
  }

  function draw() {
    const at = document.activeElement;
    if (at && at.matches("input") && limits.contains(at)) return;   // what is being typed stays
    onIn.checked = data.on;
    limits.classList.toggle("hidden", !data.on);
    defIn.value = data.default_gb;
    ignIn.value = (data.default_ignore || []).join(", ");
    dirIn.value = data.dir || "";
    dirIn.placeholder = data.default_dir || "";
    dirNote.textContent = data.note || "";
    clear(table);
    if (!data.folders.length) { table.append(h("div", { class: "empty" }, "Nobody has signed in yet.")); return; }
    table.append(h("table", {},
      h("thead", {}, h("tr", {}, ["User", "Type", "Used", "Limit (GB)", "Ignore"].map((t) => h("th", {}, t)))),
      h("tbody", {}, data.folders.map((f) => h("tr", { tabindex: "0", oncontextmenu: rowMenu([["Delete", () => remove(f), "danger"]]) },
        h("td", {}, f.user), h("td", {}, KINDS[f.kind] || f.kind),
        h("td", { class: f.used >= f.limit_bytes ? "bad" : "" }, size(f.used)),
        h("td", {}, field(f.own_gb, "Limit for " + f.user + " in GB", String(data.default_gb), (n) => setOwn(f.key, n))),
        h("td", {}, patterns(f.own_ignore, "Ignore for " + f.user, (data.default_ignore || []).join(", "), (v) => setIgnore(f.key, v))))))));
  }

  async function load() {
    try {
      data = (await api("GET", "/api/private")).data;
      draw();
    } catch (e) { fail(status)(e); }
  }

  return {
    mount(main) {
      status = h("div", { "aria-live": "polite" });
      defIn = field("", "Default limit in GB", "10", setDefault);
      ignIn = patterns([], "Default ignore", "*.tmp, cache/", (v) => setIgnore("", v));
      table = h("div", {});
      onIn = h("input", { type: "checkbox", checked: "", onchange: setOn });
      dirIn = h("input", { type: "text", class: "dir", "aria-label": "Base folder", spellcheck: "false", onchange: setDir, onkeydown: (e) => { if (e.key === "Enter") e.target.blur(); } });
      dirNote = h("span", {});
      limits = h("div", {}, h("div", { class: "private-default" }, h("span", {}, "Base folder"), dirIn, dirNote), h("div", { class: "private-default" }, h("span", {}, "Default limit"), defIn, h("span", {}, "GB")), h("div", { class: "private-default" }, h("span", {}, "Default ignore"), ignIn), table);
      main.append(status, section("Private folders", h("div", { class: "private-limits" }, h("label", { class: "private-default" }, onIn, h("span", {}, "On")), limits)));
      load();
    },
    poll: load,
  };
})();
