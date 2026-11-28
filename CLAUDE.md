# Instructions for Claude working on this project

FileDirector (`filedir`) is a Go daemon: a clustered file distribution system (`source/filesync/` is the engine: version
vectors, block hashes, swarm fetch, conflict copies, trash; `fd_*.go` adapts it to the cluster, with its own TLS
listener on port 4452) with a web file manager and a built-in MCP server. Underneath is the Distributed Gateway Load
Balancing Protocol (a VIP shared by an AGC and AFNs through per-node virtual MACs, plus anycast addresses over BGP/OSPF). The MCP endpoint
(`/mcp` and, when `web.files_group`/`files_read_group` is set, the files-only end-user site (`webfiles.go`, its sessions shared among nodes by `websessshare.go`), on one HTTPS listener per gateway address, port 443; the management GUI is not served there) is read-only apart from files: `files_status`,
`files_list`, `files_read`, `files_write` (read-write keys only), `list_nodes`, `get_topology`. Folders are `settings.files.folders`. Ports: GUI 4450, cluster 4451, files 4452;
gateway ids start at 137. It was forked from logdir (v32); the log collector is gone. This file is a
standing instruction from the project owner so it doesn't need repeating each
conversation. If you (Claude) are asked to change this project, follow the
process below without being told to.

## Release process — do this for every request that changes the project

1. **Do the requested work** (code, docs, config, whatever was asked).
**Layout.** The tarball has `README.md` and `LICENSE` at the top, `docs/` (CHANGELOG.md), `source/` (the Go
module: `go.mod`, the `main` package's `*.go`, `internal/` (the other packages, see **Code layout**), `webui/`, `testdata/`,
`filedir.conf.example`, and `VERSION`, which must sit next to `embed.go` because it embeds it and `webui/`), `contrib/`, `install.sh`,
`get.sh` (the `curl | bash` web installer: fetches the latest tag from GitHub and runs its `install.sh`; keep it working with the tag/layout rules here),
`uninstall.sh`, `QUICKSTART.md` (a GUI-first getting-started guide; keep it true when the GUI changes) and this file. All Go commands below run in `source/`; paths in this
file such as `webui/` and `testdata/` are under `source/`, and the CHANGELOG is under
`docs/`. The updater and installer expect `source/go.mod`, `source/main.go` and
`source/VERSION` (a tree in the old layout is refused with a message saying so).

**Code layout** (since v120). Packages, each importing only those before it: `internal/core` (configuration, the gateway
engines, the supervisor, certificates, backups, updates, captures, shared helpers such as `JsonError`/`WriteJSON`) <
`internal/cluster` (the signed, pinned channel, join, election, shared settings, rolling updates) < `internal/files` (the file
sync over the cluster's file port) < `internal/web` (management GUI, files site, sign-in, sessions, relay) < `internal/mcp`
(the MCP endpoint) < `main` in `source/` (CLI, `Mgmt`, the status server, alerts, scheduler, captures across the cluster, and
`embed.go`, which embeds `webui/` and `VERSION` and hands them to `web.WebFS`/`core.EmbeddedVersion`). A lower package never
imports a higher one; it reaches up through an interface the higher one fills in: the cluster through `ClusterHost` (`Mgmt`),
the web server through `WebHost` (`Mgmt`) and `StatusHost` (the status server). The file sync gives the cluster its
file-port handlers (`Cluster.SetFileRoutes`), `Mgmt` gives it `/cluster/proxy` and `/cluster/websession`
(`Cluster.SetRoutes`), and MCP hooks itself onto the web server's `/mcp` (`newMCPListeners` calls `WebServer.SetMCP`).
A file name in this document may be in `source/` or in `internal/<pkg>/`; one file's code can sit in more than one
package under the same name. Tests live in the lowest package that has everything they use (each internal package's
`embed_test.go` loads `VERSION` and `webui/` for its tests); the ones that need `Mgmt` stay in `source/`. The files
in `source/` that hold only `package main` and an "Emptied in v120" comment are the old files whose code moved, kept so a
tree copied over an older one still builds (see Notes).

**The GUI's scripts** are `webui/app/`: `core.js` (state, the API, the drawing helpers, the shell, sign-in: what
every page uses), one file per page (each adds its view to `VIEWS`), and `boot.js`. They are classic scripts that share
one global scope (no modules, no bundler), loaded in order by `index.html` with `boot.js` last; a helper that more than
one page uses belongs in `core.js`, one that a single page uses in that page's file. `files.html` (the files site)
loads `core.js`, `files.js` and `boot.js` only, and the files site serves only those (`filesSiteScripts` in
`webfiles.go`: keep the two in step). A new page is a new `webui/app/<page>.js` plus its `<script>` line in
`index.html` before `boot.js`. `webui/app.js` is an emptied file kept for the same reason as the Go ones.

2. **Build and test before packaging, not after.** From `source/` run
   `gofmt -l .` (must print nothing), `go build -o /dev/null .` (a bare `go build ./...`
   drops a `filedir` binary in the repo root — delete it if it appears), `go vet ./...` and
   `go test -race -count=1 ./...`. Don't skip straight to packaging on a
   change that could plausibly have broken something. Beyond the unit tests:
   - **Removed or renamed a setting, or changed a settings struct (`config.go`)?** The reader rejects unknown keys, so a file written by the
     previous release must still load: add the old key to `migrateOldSettings` (or the group/daemon readers), keep a file with it in
     `testdata/` (`v1_config.json`, `TestV1ConfigStillLoads`), and start the built daemon on it (`--config F --state-dir D`) before packaging.
     Then copy the new tree over the previous release's tree and build it there: a file that was deleted from the tree stays behind (see Notes).
   - **Touched the masking (`mcpmask.go`, `mcpprivacy.go`)?** `mcpmask_test.go`, `mcpmaskholes_test.go` and `mcpprivacy_test.go` must pass; the MCP files tools must show no public address at the standard level.
   - **Touched the wire format (`wire.go`)?** The golden vectors in
     `testdata/*.hex` are the reference encoding and the Go encoder
     must reproduce them byte-for-byte. A deliberate protocol change means a
     new protocol version and new vectors, called out in the changelog — never
     quietly regenerate the vectors to make the test pass.
   - **Touched the web GUI (`web.go`, `webtls.go`, `pam_*.go`, `webui/`)?**
     The daemon can reconfigure itself as root through this, so verify it
     properly, not just by compiling:
     1. `web_test.go` must cover what you changed (auth rules, CSRF, session
        expiry, config validation). Never weaken an auth/CSRF/lockout test to
        make it pass.
     2. **Real PAM check** (needs `libpam0g-dev`; `apt-get install` works in
        the sandbox): `groupadd filedir`, two users via `useradd` (one in the
        group, one not), `cp contrib/pam.d/filedir.debian /etc/pam.d/filedir`, run
        the daemon with a scratch config, then `curl -sk` the login on
        `https://127.0.0.1:4450`: the member gets in; wrong password, a valid
        user outside the group, and root are all refused with the same
        message. Remove the test users/group afterwards.
     3. **UI**: `for f in webui/app/*.js; do node --check $f; done` at minimum. For real logic, write a
        throwaway jsdom smoke test in the scratchpad (not in the repo): mock
        `fetch`, load the scripts of `index.html` in order with `window.eval`, and drive the
        actual clicks/submits (login, tab polling, config save payload types,
        error display, 401 back to login). Look at the result in headless
        Chromium (`playwright-core` with `/opt/pw-browsers/chromium-*/chrome-linux/chrome`,
        `colorScheme: "light"` and `"dark"`) when layout or theme changed.
     4. Hard rules for the front end: no inline `<script>`/`style=` and no
        `innerHTML` (the CSP forbids the first and the second is an XSS hole —
        use `textContent` via the `h()` helper); the theme follows the
        `prefers-color-scheme` media query unless the sidebar toggle (Auto / Light / Dark,
        kept in localStorage, applied as `data-theme` on `<html>`) forces one.
   - **Touched config history, cluster, certificates or updates
    (`configver.go`, `cluster*.go`, `shared.go`, `certmgr.go`, `update.go`,
    `mgmt.go`, `ops.go`, `cli.go`, `web_mgmt.go`)?** The in-process tests are
    necessary but were not enough: a live run found six real bugs they missed.
    So also run **two or three real daemons** from one scratch dir each
    (`--config ./filedir.conf --state-dir ./state --status-socket ./s.sock`,
    `"groups": []` keeps it idle, give each distinct `web.listen`/`cluster.listen`/
    `cluster.self` on 127.0.0.1, plus a
    throwaway PAM user as in the web check) and drive them through the CLI and
    the HTTPS API: join (`--yes --cluster-join`), a shared edit on a replica
    (must reach the primary and every node while per-node fields stay local),
    `--cluster-promote`, certificate install/revert (all nodes must serve it),
    versions (list/diff/restore), and an update: `--update-upload` a copy of the
    tree with a higher `VERSION`, then `--update-push all` — every node must
    build, re-exec and reach `guard.json` state `ok` (about 20 s per node; the
    build needs go, gcc and the PAM headers). Use *relative* paths for
    `--state-dir`/`--config` once: that once broke the build. The daemons share
    one `filedir` binary here, so the update rebuilds the file they all run — use
    a copy per node if that matters. Afterwards kill them, `ip link del
    filedir1.1` (a config with no `groups` key still creates a default group and a macvlan; `"groups": []` is really empty),
    remove the PAM user/group/`/etc/pam.d/filedir`. In the UI, look at the
    History/Certificate/Cluster/Updates tabs against a live daemon in
    Chromium (light and dark) and click through them: jsdom missed a null list
    and a nested-array render bug that Chromium showed immediately. JSON lists
    the GUI maps over must serialise as `[]`, never `null`.
  - **Touched `install.sh` / `uninstall.sh`?** They run as root on other
     people's machines, so: `bash -n` + `shellcheck -x -S warning` clean; a
     `--dry-run` per family using `FILEDIR_OS_RELEASE` with fake os-release files
     (ubuntu, debian, linuxmint, fedora, rocky, almalinux, centos, arch,
     manjaro, endeavouros; alpine must be refused) plus
     `FILEDIR_ASSUME_MISSING=gcc,pam,ip,tar,go,curl FILEDIR_FORCE_GO_DOWNLOAD=1`
     (dnf needs a stub `dnf` in `PATH` on Debian-family sandboxes); then a real
     run in the sandbox with a shim `systemctl` (`FILEDIR_SYSTEMCTL`,
     `FILEDIR_FORCE_SYSTEMD=1`, `FILEDIR_SETTLE=0`): fresh install, same-version
     no-op, upgrade (copy the tree, bump its VERSION), forced-failure
     rollback, downgrade refusal, uninstall with and without `--purge`, a
     customised PAM file surviving. Test the Go download against a local
     `python3 -m http.server` via `FILEDIR_GO_BASE_URL` (go.dev is unreachable
     from the sandbox), including a wrong-checksum refusal. Undo every sandbox
     change afterwards (group, `/etc/pam.d/filedir`, `/var/lib/filedir`, `/run/filedir`, units).
     Never let the uninstaller delete a config/cert without `--purge`, or a
     PAM file/group it didn't create.
   - **Touched the Users page (`users.go`, `users_cli.go`, `/api/users`)?** These run
     `useradd`/`usermod`/`userdel`/`chpasswd` as root, so the unit tests (fake `usersRun`) are
     not enough: with a real PAM setup (as in the web check) add a user through the CLI, sign in
     as it over HTTPS, add/expire/re-password/delete another through the API, and check an
     expired account and an old password are refused. Names are validated before they reach a
     command, passwords go to `chpasswd` on stdin only, and only members of the GUI group can be
     changed. Every change is also sent to the other cluster nodes (`/cluster/users`, as the hash): check it
     with two daemons where the second runs in its own mount namespace with a private copy of `/etc`
     (`unshare -m`, `mount --bind etc2 /etc`), because on one host both would share one passwd file.
     Remove the test users, group and PAM file afterwards.
   - **Touched the node picker (`proxy.go`, `proxyPrefixes`, `LOCAL_API` in
     `webui/app/core.js`, `/cluster/proxy`)?** A new `/api/` route is relayable only if its
     prefix is in `proxyPrefixes` (everything but login/logout/session is), and
     `LOCAL_API` in the JS must match; the picker's own node list is the one call
     made with `api(..., true)` (always the login node). Live-check two
     clustered daemons: pick the other node, change something, confirm the history
     actor reads `user via addr` on that node.
   - **Added/changed a page, a CLI flag or a setting?** Update `webui/help.js` (one
     topic per page, each with a "Command line" block); `TestEveryPageHasHelp` fails
     when a page has no topic. Live-check the "?" panel in Chromium (light and dark).
   - **Touched the start gates (`startGroupWhenReadyLocked`, `onGatewaySubnet`)?**
     A gateway starts only when this node has an address in its VIP subnet (v4; v6 if it has a global v6 address)
     (grey "not running here" otherwise, never counted as serving). Live-check with a VIP on a subnet eth0 is not in, then
     `ip addr add` one and watch it start.
   - **Touched `power.go` / the Power page?** The tests fake `powerRun`/`powerStart`;
     for a live check put fake `shutdown`/`systemctl` scripts first in the daemon's
     `PATH` (never reboot the sandbox) and drive the CLI and the page with them.
   - **Touched leave/handover, MAC takeover or the hello flags?** Unit tests are
     not enough here: a real two-node run found three bugs they missed (the
     switch keeping a MAC on its old port, a restarted node pulling the controller
     role back, a leaving node rebuilding its MAC). The sandbox can do it: a bridge,
     two network namespaces joined by veth pairs, one daemon per namespace
     (`ip netns exec`), a third namespace as client that pins the VIP's neighbour
     entry (`ip neigh replace … nud permanent`) to the restarting node's virtual MAC
     `00:1a:7c:<group>:<slot>:00` and queries the VIP every 100 ms while you
     SIGTERM and restart a node. Failures must stay ≈ 0 s for both a controller and
     a forwarder restart. (`ip netns` and bridges work; there is no `ping`.)
   - **Touched the MCP listeners (`mcplisten.go`, `noGatewayListener`, `settings.mcp_port`)?** One listener per gateway
     address, bound with IP_FREEBIND, serving `/mcp` only; the GUI refuses connections that arrive on a gateway address;
     `mcpServing` (not the GUI) decides whether anycast addresses are carried. The sandbox can bind a non-local v4 address
     (`192.0.2.x`) but has no IPv6, so the v6 bind is not verified here; say so in the changelog.
   - **Touched anycast addresses (`anycast.go`, `GroupConfig.ExtraVIPs`)?** They are
     independent of the election and must never restart a gateway (`restartDiffers`
     ignores them; `Reload` swaps them in place). Each is on `lo` with a 10 s lifetime
     renewed every 3 s, and is removed when the MCP listeners are not serving (`serviceUpFn`, health.go), the group
     stops/pauses, or filedir stops. Live-check (the sandbox has no IPv6, so only v4):
     `ip -4 addr show dev lo` shows it with `valid_lft 10sec`, a query to it is answered,
     stopping the MCP listeners withdraws it, `kill -9` removes it within ~10 s,
     SIGTERM at once; two clustered daemons (a gateway on a subnet the host is not
     on, so it only replicates) must agree after an edit on either.
   - **Touched BGP (`bgp.go`, `bgp_cli.go`, `VIEWS.anycast`/`VIEWS.anycastop`/`VIEWS.anycaststatus`)?** The settings are per node
     (never in `SharedConfig`), the config key is a pointer with `omitempty` so a config
     that never used BGP stays readable by older versions (they reject unknown keys), and
     every value that reaches `frr.conf` is validated (no injected lines). The sandbox can
     run the real thing: `apt-get install frr`, a fake `systemctl` first in the daemon's
     `PATH` mapping `restart|start|reload frr` to `/usr/lib/frr/frrinit.sh`, a veth pair to
     a network namespace running a peer `bgpd -n` (as user frr, config and run dir owned
     by frr), a gateway with an anycast address (a second FRR instance for the peer: `ip netns exec peer /usr/lib/frr/frrinit.sh start peer` with `/etc/frr/peer/{daemons,frr.conf,vtysh.conf}` owned by frr, `zebra`+`bgpd`+`bfdd` all on, and `no bgp ebgp-requires-policy` on the peer; BFD needs zebra). Check: session Established, BFD `up` at the peer, the peer
     receives the `/32`, a route the peer announces is NOT installed here, stopping the
     web listener or `kill -9` withdraws it at the peer within ~10 s, clearing the AS (`--asn off`) removes the
     section and the marker (give it ~10 s). Restore `/etc/frr/frr.conf` and `daemons` afterwards (back them up
     first), remove the namespace and veth.
   - **Touched the file engine (`source/filesync/`, `fd_*.go`, `settings.files`)?** `go test -race ./filesync` must pass, and
     the 5-node soak (`TestSoak`, seeds 1..12 by default; run a few hundred when the merge rules change) must converge with no
     lost file. The rules: equal or lesser vector skips, greater takes, concurrent: a change beats a delete, else later ModNs,
     then higher `By`; the loser becomes a `sync-conflict` copy; adopting a concurrent winner does `merged.Bump(node)`. Names
     from a peer are hostile: `ValidName`, symlink-parent refusal and `O_NOFOLLOW` must stay, and `.filedir` marker plus the
     mass-delete guard must keep working. File traffic (port 4452) goes through the cluster's signed, pinned TLS only. A new MCP
     tool needs its name in `requireGateTools`. Live check (not done in v1): two real daemons on 127.0.0.x with a folder each,
     write on one, see it on the other, edit both while one is stopped, restart, and look for the conflict copy.
   - **Touched engine stop/leave or controller election?** A stopping controller
     sends `pktResign` and the best remaining node becomes controller at once and
     takes over the old controller's vMAC (`takeOverControllerSlotLocked`); update
     restarts wait for `waitUntilSafe`. Keep the tests in `engine_test.go` passing.
   - **Touched the canvas (`canvas.go`, `VIEWS.topology`) or the shared `Settings` block?**
     The colours are computed once, in `buildCanvas` (GUI and `--canvas` both
     use it) — never re-derive status in JavaScript. Anything a form or the
     Settings page rebuilds from fields must carry the `settings` fields through
     untouched. A config with the old `ntp` block is refused on purpose
     (`DaemonConfig.UnmarshalJSON`), so nothing that still writes it can drop the settings. An explicit
     `"groups": []` must stay empty; only a *missing* key means the default group.
   - **Touched election/AFN logic?** Add or extend a test in `engine_test.go`
     (feed `onPacketLocked` crafted packets); this code has had a real bug
     (a higher-priority joiner stuck in SPEAK) that only such a test catches.
3. **Cross-compile every release**, not just once — a later change can
   silently break a platform nothing here runs. For each of `linux/amd64`,
   `linux/arm64`, `linux/arm`, `linux/386`, `linux/riscv64` run
   `GOOS=<os> GOARCH=<arch> go build -o /dev/null .`. filedir is Linux-only
   (macvlan, AF_PACKET, inotify); don't add other OSes. `linux/mips*` compiles
   but `SO_REUSEPORT` (hard-coded to 15 in `util.go`) is wrong there — don't
   list it as supported unless that constant is made per-arch first. If a new
   target is added, add it to this list in the same change.

   **cgo caveat (PAM):** the web GUI's PAM binding is cgo (`pam_linux.go`).
   Cross-compiles run with cgo off and so build the fail-closed stub
   (`pam_stub.go`): they prove the code compiles, not that a PAM build works,
   and a binary built that way will refuse to start the GUI. Only the native
   build (amd64 in the sandbox) is actually verified with PAM; say so in the
   changelog. Don't "fix" this with a `CGO_ENABLED=0` path that serves the GUI
   without PAM — the stub must keep failing closed. Also run
   `CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...` so the stub path
   stays healthy.
4. **Bump `VERSION`.** It's a single plain integer (no `v` prefix, no semver)
   at `source/VERSION`, embedded into the binary (`embed.go`, `version.go`,
   `filedir --version`). Increment it by exactly 1 (the numbering restarted at 1 for filedir). `TestVersionIsPlainInteger`
   fails if the file is malformed — fix the file, don't weaken the test.
5. **Append a new entry to the top of `docs/CHANGELOG.md`**, immediately below the
   `# Changelog` header (and any `## [Unreleased]` line), in the style of the
   existing entries (the history before v1 was removed on purpose; v1 is the first entry): `## [vN] - YYYY-MM-DD — <short summary>` where `N` is the
   new VERSION and the date is the date of the change, then `### Added` /
   `### Fixed` / `### Changed` sections as appropriate, plus `### Verified`
   and `### Not verified`. Say what changed, why, and exactly what was run.
   Do not rewrite or renumber older entries.
   New gateways are numbered from 137 (`firstGroupID`); keep tests that build a config by hand on explicit group numbers.
6. **Repackage the whole project into a `.tgz`** named `filedir_v<VERSION>.tgz`
   with the project directory itself (`filedir/`) at the top of the archive, so it
   re-extracts to `filedir/`. Source only: no built binaries, no scratch files,
   no `.tmp` leftovers (check `tar tzf` before handing it back).
7. **Hand the `.tgz` back** as the deliverable. Don't just describe the
   changes — the person expects a fresh archive every time, without having to
   ask.

Do steps 4–5 after every other file change (including this file and the
README), so the version and changelog describe the final tree.

## Notes

- **Never delete a file from the tree in a release.** Trees get copied over older ones, and a leftover old file that no longer compiles breaks the update (`go build failed`). Empty the file instead (`package main`, or the package it was in, and a comment) and keep it.

- **NO BANNERS. Ever.** Never add a banner, notice bar or status message line to the GUI: not for
  progress ("Scanning…"), not for success ("Saved", "finished"), not for info or warnings. State goes
  in the control itself (tooltip, button label, a few words of small text beside it, a row's colour).
  Do not call `say(status, "info"|"warn", …)` in new code. Not even a red one: no box, no bar, no background,
  no border. A failure the person must act on is plain red text (no box) beside the control that failed, and nothing else. When touching a page, remove any banner you find
  in the code you are changing. The owner has repeated this many times; do not make him say it again.

- **No update or status text between cards.** Never put a line of update/progress/status text in the gap between two cards on a page (e.g. "This node is holding back its queued update…"). Anything of that kind goes inside a card, in a control's tooltip or state, or in `webui/help.js`.

- **GUI text: keep it short.** Don't add explanatory paragraphs, hints or notes to pages, forms or tables.
  If something needs explaining, put it in `webui/help.js` (the "?" panel) and nothing on the page itself.
  A label, a placeholder and at most a few words of hint are the limit. Don't add any text the owner didn't ask for.

- **Field descriptions: one line, never longer than the field.** The text under a form field (its `hint`, and the range line `rangeHint` draws under a number field) is one line and no wider than the field it sits under, about 40 characters, e.g. `Host or host:port.` or `10 to 600 s. Default 30.` Nothing longer, nothing that wraps (`.f .hint` is `nowrap`, so a longer one is cut off). The full explanation goes in `webui/help.js`. `TestFieldHintsAreShort` fails a longer hint. The same holds for the notes under a section heading.

- The process applies to substantive changes (features, fixes, docs,
  refactors). Pure Q&A that changes nothing on disk needs no version bump.
- A pure packaging fix (archive name, permissions, directory layout) that
  changes nothing in the project's code, tests or behavior doesn't need a bump:
  note it under the current version's changelog entry in a short
  `### Packaging fix` subsection and keep the archive name matching.
- If a request is big enough to split into several changelog-worthy pieces in
  one sitting, one bump and one entry covering all of it is fine, and one
  `.tgz`.
- Keep changelog entries specific about what was built or fixed and why, and
  honest about what wasn't verified. The hardest parts of this project to
  verify — multi-host election on a real wire, ARP/NS steering to vMACs, an
  AFN answering for the VIP through `lo` + `arp_ignore` — can't be exercised in
  the sandbox; say "not verified" rather than implying they were.
- Dependencies: the project is stdlib-only on purpose (inotify, AF_PACKET and
  multicast use `syscall` directly). Don't add a module for something small;
  if one is truly warranted, say so in the changelog.
- Name: the project is FileDirector, `filedir` for short. The wire protocol and packet magic are
  protocol identity, not branding — they stay as they are. The default HMAC key is still `"ntpdir"` (a config that sets a key
  explicitly is unaffected, and a new gateway gets a random key). Don't rename them as part of a branding cleanup.
- Web GUI invariants (don't regress without saying so in the changelog):
  login = PAM success **and** membership of the configured group; one generic
  error for every login failure; sessions are random tokens in HttpOnly,
  Secure, SameSite=Strict cookies; every POST/PUT needs the session's CSRF
  token and a same-origin request; failed logins are throttled; the GUI fails
  closed without PAM; no HSTS header (it is per host, not per port). The GUI
  listens on all interfaces by default and can reconfigure a root daemon, so
  keep the README's "bind it to a management address" advice.
- Management-layer invariants (don't regress without saying so in the
  changelog): management commands and `assert-agc` on the status socket are
  root-only (`SO_PEERCRED`); cluster requests need the pinned node identity
  *and* the HMAC signature with timestamp/nonce; join codes are single use and
  expire after an hour; promotion is always an explicit admin action (never
  automatic), apart from the primary role moving on purpose with a planned restart or update and, for an update, going back to the node that had it when the update is over (`primaryHome`, `returnPrimaryHome`); only the primary applies shared-config changes; a GUI
  certificate change must not restart the listener or drop sessions; an update
  never replaces the running binary without keeping `filedir.prev` and the boot
  guard (auto rollback after repeated failed starts). The management layer
  stays independent of the AGC/AFN election.
- Election ties compare IPs as text; this is part of the protocol. Don't "fix" that
  without a protocol-compat plan.
- If you are a future Claude, in any session type, asked to work on this
  project and this file's process hasn't been mentioned, read this file before
  starting anyway.
