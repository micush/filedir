# FileDirector

FileDirector (`filedir`) keeps folders identical on several machines. You pick a folder on one node, give it a name, and every node that has a folder with that name ends up with the same files. Write to any node and the change shows up on the others, usually within about 40 seconds. There is no central copy. If a node is down, it only misses what changed while it was away, and it catches up when it returns.

It is a single Go program that uses nothing outside the standard library. It shares its cluster, shared virtual IP (VIP), web GUI, MCP server and update machinery with its sibling programs flowdir and logdir.

![The Files page](snaps/files.png)

## Contents

- [Features](#features)
- [What you get](#what-you-get)
- [Sync clients](#sync-clients)
- [Status](#status)
- [Ports](#ports)
- [How it works](#how-it-works)
- [Install, upgrade, uninstall](#install-upgrade-uninstall)
- [Connecting an assistant](#connecting-an-assistant)
- [MCP tools](#mcp-tools)
- [Security](#security)
- [MCP usage](#mcp-usage)
- [Privacy levels](#privacy-levels)
- [Clustering](#clustering)
- [Anycast addresses, BGP and OSPF](#anycast-addresses-bgp-and-ospf)
- [Neighbor discovery (LLDP)](#neighbor-discovery-lldp)
- [File distribution](#file-distribution)
- [Private folders](#private-folders)
- [DNS registration](#dns-registration)
- [Configuration file](#configuration-file)
- [Build from source](#build-from-source)
- [License](#license)

## Features

### Keeping folders the same

- **Any node can write**: a change shows up on every node that has the folder. There is no central copy. See [File distribution](#file-distribution).
- **Quick**: changes are noticed within about a second, and a scan every 30 seconds is the safety net.
- **Fast transfers**: blocks are fetched from several nodes at once, also from nodes that are still receiving the file, and each block's hash is checked.
- **Conflicts lose nothing**: the version that loses is kept beside the winner.
- **Per folder**: its own path on each node, ignore patterns (on top of the always ignored system files of macOS, Windows and Linux), a size limit and how long the trash is kept.
- **Catches up**: a node that was down gets what it missed when it returns.

### Safety nets

- **Trash** for replaced and deleted files, 30 days unless you change it.
- **Mass deletes refused**, and an unmounted disk is not taken for an empty folder.
- **Disk limit**: a folder stops taking files when its disk is 80% full.
- **Encrypted between nodes**, with pinned certificates and signed requests.

### Getting at the files

- **File manager in the browser**: upload files and whole folders by dropping them, download as a zip, copy, move, rename, delete and restore. A broken upload carries on where it stopped.
- **WebDAV**, to mount the folders as a network drive.
- **A files site** on the shared addresses for people who only need their files, with its own sign-in and groups.
- **Public links** that download one file for 1 to 30 days.
- **A private folder** for everyone who can change files, which only they can open. See [Private folders](#private-folders).
- **Sync clients** for Windows, macOS and Linux, which keep chosen folders on a computer in step both ways and update themselves. See [Sync clients](#sync-clients).
- **Upload from URL**: the node fetches a file by itself.

### Alerts

- **State of the nodes**: gateways, certificates, backups, CPU, memory and disk.
- **Webhook**, acknowledge, silence, and repeats while an alert is open.

### High availability

- **One shared address** (IPv4, IPv6 or both) served by every node, so people and assistants keep the same address when a node fails or restarts. See [How it works](#how-it-works).
- **Load spread over the nodes**, with virtual MAC addresses or the nodes' own. Nodes find each other by multicast or a unicast list.
- **Anycast addresses** announced over BGP (with BFD) or OSPF, and withdrawn by a node that cannot answer. See [Anycast addresses, BGP and OSPF](#anycast-addresses-bgp-and-ospf).
- **Pause a node** for maintenance; the others take over first.

### Running the cluster

- **Managed from any node**: shared settings and certificates are copied to all of them. See [Clustering](#clustering).
- **Automatic failover** of the primary role with three or more members.
- **Updates one node at a time**, uploaded or fetched from GitHub. The first node has to run well before the rest follow, and a failed update is rolled back.
- **Configuration history**: every change is saved, and can be compared, restored and downloaded.
- **Scheduler** for backups, pauses, restarts, updates and commands of your own.
- **Backups of the nodes** over SFTP, to your servers or to each other.
- **DNS registration** of the nodes and gateways by signed dynamic updates. See [DNS registration](#dns-registration).

### Managing it

- **Web GUI** on every node, in light, dark or automatic colours, with help for every page and field. The files site is on the shared addresses.
- **Command line** for the same jobs.
- **Sign-in** with system accounts, LDAP or Active Directory, Google, Microsoft or any OpenID Connect provider, with read-only accounts and a lockout after failed attempts.
- **Certificates**: install your own, create a request, or start with the self-signed one.
- **Node charts, packet capture and log**: on one node or the whole cluster. Captures open in Wireshark.
- **Network tools** in the right-click menus: ping, traceroute, lookup, scan and whois.
- **Monitoring by others**: Prometheus metrics, SNMP, syslog forwarding and LLDP.
- **Troubleshooting bundle** in one download.

### AI assistants (MCP)

- **List, read and download files** over [MCP](https://modelcontextprotocol.io), and with read-write access upload, move, delete and restore them. See [MCP tools](#mcp-tools).
- **Access by address or key**, with an expiry date if you like.
- **Privacy levels** hide addresses, AS numbers, serial numbers and words of your own from an assistant. See [Privacy levels](#privacy-levels).
- **Usage**: who asked what, how often and how much. See [MCP usage](#mcp-usage).

## What you get

**Folders.** Configure ▸ Public Folders is the list of folders to keep in step. Each has an id, a path on the node, optional ignore patterns, a size limit and a trash retention. The same id on two nodes means the same folder, and the path can differ from node to node.

**Renaming a folder or changing its path.** A new id on the same path keeps the folder's index, so its files are there at once. A new path makes each node move the folder there by itself, trash included; the new path must be missing or empty, otherwise nothing moves and the folder stays closed with the reason until you empty it or change the path back. A move to another disk copies the files and leaves the originals under the old name ending in `~moved`. Do not change the id and the path in one go (that is a new folder, and nothing moves). Upgrade every node before doing either. Sync clients and public links go by the id, so they do not follow a rename.

**Fast transfers between nodes.** A node that needs a file asks every node that has that version for blocks, in parallel, and checks each block's hash as it arrives. If one node fails, it asks another. Big files are shared while they are still on their way: nodes tell each other which blocks they already have and take blocks in different orders, so a new file spreads over all the nodes' uplinks instead of just the first one's. The protocol is our own and does not speak BitTorrent.

**Encryption.** Nodes talk over TLS with pinned certificates, and every request is signed. File traffic has its own port, 4452.

**Conflicts.** Each file carries a version vector. If two nodes change the same file at the same time, a change beats a delete, and otherwise the later modification wins. The loser is kept next to the winner as `name.sync-conflict-DATE-TIME-NODE.ext`, so nothing is lost.

**Safety nets.**
- A folder must contain a `.filedir` marker, so an unmounted disk can't pass for a mass delete.
- A sync that would delete more than half of a folder (and more than 100 files) is refused.
- Replaced and deleted files go to `.filedir/trash`, for 30 days unless you change it.
- Symlinks are never followed out of a folder.
- Synced folders stop accepting files when their disk is 80% full (you can change the limit).

**A file manager in the browser.** The Files page has a folder tree and a list. There are no buttons: everything is in the right-click menu. Click selects, Ctrl+click and Shift+click select several, and the menu then acts on the whole selection. You can drop files and whole folders from your computer onto it to upload them, and download a folder or a selection as a zip. Copy, move and upload show progress in the footer, and a copy can be cancelled. An upload that is cut off carries on where it stopped.

![The right-click menu on a file](snaps/files-menu.png)

Properties gives a file and a folder the same facts. For a folder, the size is everything underneath it.

![Properties of a folder](snaps/properties.png)

**Quick change detection.** A change made on a node's disk is noticed within about a second (inotify), and the other nodes are told right away. A scan every 30 seconds remains as a safety net.

**Sync clients.** Apps for Windows, macOS and Linux keep folders on a person's computer the same as on filedir. See [Sync clients](#sync-clients).

**WebDAV.** The files site also speaks WebDAV at `/dav/`, so you can mount it as a network drive in Windows or Finder, or use it with rclone. It uses the same sign-in and groups as the Files page. A file the ignore patterns cover can still be written, read, deleted and renamed by its name over WebDAV, so that programs which save through a temporary file (such as `*.tmp`) work; it is not listed and does not reach the other nodes.

**The files site.** People who only need their files get the Files page and nothing else, on the gateways' addresses (the VIPs and anycast addresses) at port 443, with a sign-in of its own. They never see a cluster setting. Sessions are shared between nodes, so being sent to a different node doesn't sign anyone out. Two public-link features live here too. **Copy public link…** makes a link that downloads one file with no sign-in, for 1 to 30 days. It is signed with a key derived from the cluster secret, so every node accepts it, and it can't be withdrawn before it expires. **Upload from URL…** has the node fetch an http or https address into the folder in the background, and the footer shows how far it has got, with a Cancel button. Its own address and link-local addresses are refused.

**MCP.** An assistant can call `files_status`, `files_list`, `files_read`, `files_download_url`, `list_nodes` and `get_topology`. Read-write keys can also upload (`files_write`, `files_upload_url`) and make folders, copy, move, rename and delete files (`files_mkdir`, `files_copy`, `files_move`, `files_delete`), and look at, restore from and empty the trash (`files_trash`, `files_trash_restore`, `files_trash_empty`). Nothing else can be changed through MCP.

**Monitoring.** Monitor ▸ Files lists every folder on every node, and shows how each node stands with each other node and which large files are being copied right now.

![Monitor, Files](snaps/monitor-files.png)

The pictures in this README come from the GUI running against made-up data, so the names and numbers in them are examples.

Several nodes can share a gateway VIP (see below), and you can manage the whole cluster from any node, in the GUI or on the command line.

## Sync clients

FileDirector Sync keeps folders on a computer the same as folders, or subfolders, on filedir. You choose what to sync. New, changed, renamed and deleted files go both ways, without being asked about, and any account that may sign in to the files site can use it (a read-only account only receives). It is written in Go with nothing outside the standard library, so each build is one program that needs nothing installed.

It talks to port 443 on a gateway address. Enter the server, your name and password. A local or directory (LDAP or Active Directory) account works. A user name with `@` is a single sign-on account (Google, Microsoft or another OpenID Connect provider): enter the e-mail address and press **Sign in**, and the browser opens. There is no password box for such a name. The browser shows its own warning for a self-signed certificate. A browser sign-in lasts 30 days, then you are asked to sign in again. A password is never accepted for a name with `@`, here or on the web pages. If the certificate is not one the computer knows, such as a self-signed one, it is shown to you; accept it and only that certificate is trusted from then on.

### Install

| Computer | File | How |
|---|---|---|
| Windows 10/11, Intel/AMD | `FileDirectorSync-<version>-windows-amd64.exe` | run it |
| Windows on ARM | `...-windows-arm64.exe` | run it |
| Windows 7/8, 64-bit or 32-bit | `...-windows-legacy.exe`, `...-windows-legacy-x86.exe` | run it |
| macOS 13 and later | `...-macos.zip` | unzip, drag to Applications |
| macOS 10.13 to 12 (Apple silicon from 11) | `...-macos-legacy.zip` | unzip, drag to Applications |
| Linux, Intel/AMD or ARM 64-bit | `...-linux-amd64`, `...-linux-arm64` | `chmod +x`, then run it |

**Windows.** Settings has **Add to Start menu** (no administrator needed; the program is copied to `%LOCALAPPDATA%\Programs`) and **Start at login**. The program is not signed: Windows usually warns once (**More info**, **Run anyway**), and a Windows 11 computer with Smart App Control on does not run it at all. Running a newer download replaces the installed program.

**macOS.** The app lives in the menu bar; Settings sets it to start at login. It is not signed or notarized, so the first time macOS refuses it: on Monterey, Control-click it and choose **Open**; on newer releases, use **Open Anyway** under System Settings, Privacy & Security. Errors are written to `~/Library/Logs/FileDirectorSync.log`.

**Linux.** The app offers to add itself to the applications and to start at login. Where a release comes with `FileDirectorSync-<version>-linux-install.sh`, `sh` that file does the same for either processor. It speaks X11 (XWayland on a Wayland desktop), uses a TrueType font of the system and follows the light or dark setting. It takes no typing through an input method (as for Chinese or Japanese); paste such text instead. GNOME shows tray icons only with the AppIndicator extension (Ubuntu has it; on Fedora install `gnome-shell-extension-appindicator`); without it, syncing works and the window is how you change settings. `filedir-tray uninstall` removes the app again; folders and settings stay.

### The window

Tabs for status, folders, account, settings and about. The tray or menu bar icon opens it and has the folders, sync now and pause. Closing the window keeps syncing; **Quit** stops it.

Under Settings:

- **Files at once**: 1 to 10, default 4. More helps with many small files on a link with a long round trip.
- **Upload limit** and **Download limit**, in Mbps.
- **Follow symbolic links**.
- **Compress transfers**, on by default. It is used where it saves time: not for photos, video or archives, and not on links quicker than about 160 Mbps.

The sign-in is kept in the system's credential store (on Linux the desktop keyring, if there is one; otherwise `~/.config/filedir-sync/config.json`, readable by you only). With a directory account and no directory service account, the app keeps your password in the credential store and signs in again every four hours; without such a store the password is asked for again after a restart.

### What happens to your files

- If a file changed on both sides, the server's version keeps the name and yours is kept beside it as a conflict copy.
- What a sync replaces or removes on the computer goes to `.filedir-sync/trash` in the folder for 30 days. Do not delete `.filedir-sync`: without it the folder is not synced.
- A connection that drops or stalls is given up and tried again; an upload or download that was cut off carries on.
- The client asks the server for changes about every 30 seconds, at a slightly random time so that many clients do not ask at once. A change made on the computer is sent at once where the system tells of it (macOS: the folders are looked over every few seconds).

**Changing a synced folder.** Right-click a folder under **Folders** for **Open**, **Edit** and **Delete** (Delete stops syncing it; no files are deleted). **Edit** changes any of it: the folder on the server, what of it, the folder on this computer, and what is left out. Nothing is deleted on either side. A new folder on this computer that is missing or empty gets the files moved to it, and nothing is transferred again (on another disk they are copied, and the old folder stays). If the new one already has files, or you pick another folder on the server, the two are compared as when a folder is added: what differs is sent and fetched, and the form says so before you save.

**Leaving files out on one computer.** Each synced folder has a **Leave out** field, when you add it and under **Edit**: patterns with commas between them, such as `*.iso, work/cache/`. A pattern is held against a name and against the path from the top of that synced folder, capitals make no difference, and one ending in `/` covers folders only. What is left out is neither sent nor fetched, and **nothing is deleted** on either side: what is already on the computer or the server stays, and you can delete your copy without touching the server's. Take a pattern away and the files are compared again: missing ones are fetched (or sent, if the server no longer has them), and ones that differ become conflict copies. Deleting or renaming, on the computer, a folder that still holds left-out files on the server keeps those files there, and the folder comes back without them. For the command, use `add --exclude` or `exclude --local DIR --exclude "..."`.

**Leaving files out everywhere.** Set **Ignore** patterns on the folder (Configure ▸ Public Folders), such as `*.iso` or `node_modules/`. They apply to every client and to the copying between nodes, and files already there are left where they are. **Max MB** leaves out large files. Files that systems and office programs leave behind (`.DS_Store`, `Thumbs.db`, `desktop.ini`, lock files) are always left out.

### Very large folders

A client keeps its list of a folder on disk, not in memory, so a folder with a million files needs no more memory than a small one; a pass that finds a change still takes tens of seconds there. Such a folder is looked over less often the longer a look takes (the server is still asked every 30 seconds).

On Linux, on servers and computers alike, raise `fs.inotify.max_user_watches` above the number of folders, or changes are found by the timed looks only; on a server that means a whole scan every 30 seconds. A server holding a million files uses about 800 MB of memory.

### Updating the clients

A client from version 169 on updates itself from a folder named `FileDirector_Clients` at the top of a synced folder on the server. Put the new builds there, under the names above, from the admin interface (port 4450, Files), which is the only way to change that folder: the files site, WebDAV, sync clients and MCP can only read it. Clients do not sync it to anyone's computer.

A client looks when it starts, every four hours and when its About tab is opened, and offers the highest version of its own kind that is newer than itself. Nothing is installed until it is clicked. The new program is first run to say its version; if it does not run or says another number, the old one stays. The command does not update itself.

Whoever can sign in to the admin interface, or has a shell on a node, decides what the clients run.

### The command

For scripts and computers without a desktop. On one computer use the app or the command, not both at once.

```
go build -o filedir-sync ./client/filedirsync     # in source/; set GOOS for windows or darwin
./filedir-sync login --server https://files.example.com --user pat
./filedir-sync folders
./filedir-sync add --folder docs --local ~/docs
./filedir-sync watch
```

With a single sign-on account, `login --server https://files.example.com --user name@example.com` opens the browser (it has to be on the same computer). Also `sync` (one pass), `exclude`, `remove`, `logout` and `version`. `add --sub PATH` syncs one subfolder. `login --insecure` switches the certificate check off, which lets anyone who can intercept the connection read the password. The API is described in [docs/SYNC-API.md](docs/SYNC-API.md).

### Build the apps

In `source/`:

```sh
CGO_ENABLED=0 go build -o filedir-tray ./client/filedirtray                                        # Linux; GOARCH=amd64 or arm64
CGO_ENABLED=0 GOOS=windows go build -ldflags="-H windowsgui" -o FileDirectorSync.exe ./client/filedirtray
```

For macOS compile `./client/filedirtray` twice with `CGO_ENABLED=0 GOOS=darwin` (`GOARCH=amd64` and `arm64`), make the icon with `ICNS=icon.icns go test -run TestICNS ./client/filedirtray` (on Linux), and join them with `go run ./client/macbundle` (its flags are at the top of its source).

The legacy builds (Windows 7/8 and Server 2008 R2 to 2012 R2, macOS 10.13 to 12) are made with Go 1.20 in a copy of `source/` whose `go.mod` says `go 1.20`; Go 1.20 gets no more security fixes. The client must therefore keep building with Go 1.20: no `range` over a number, its own `min`, `max` and `client/slices`, and a copy of any loop variable that a function holds on to.

## Status

| Area | State |
|---|---|
| VIP election, anycast, BGP, OSPF, LLDP, cluster, users, backups, scheduler, updates | built in |
| File sync | version vectors, block hashes, swarm fetch (partly downloaded files are shared too), conflict copies, trash, tombstones |
| File manager | the Files page: tree, multi-select, drag-and-drop upload, zip download, edit, rename, copy, delete, properties |
| Files site | the Files page alone, on the gateway addresses at port 443, for end users, with shared sessions |
| MCP | `files_status`, `files_list`, `files_read`, `files_download_url`, `list_nodes`, `get_topology`, and, for read-write keys, `files_write`, `files_upload_url`, `files_mkdir`, `files_copy`, `files_move` and `files_delete` |
| Web GUI | Files (the default page), Topology, Monitor (including Files), Configure (including Folders) |
| Sync clients | Windows, macOS, Linux (KDE and GNOME), a command for scripts, self-update |
| Not yet | permissions per folder (access is full or read-only, by group, for everything), a history of file versions beyond the trash, public links to folders or for uploading, or links that can be withdrawn, mobile apps, files fetched only when opened, rarest-first block ordering |

## Ports

| Port | Use |
|---|---|
| 4450 | web GUI |
| 4451 | cluster (join, config, updates) |
| 4452 | file transfer between nodes (`cluster.file_listen`) |
| 443 | the files site, WebDAV, the sync clients and MCP, on the gateway addresses |

Gateway ids start at 137.

## How it works

A **gateway** is one shared address, its VIP (IPv4, IPv6 or both), served by several nodes. The nodes of a gateway find each other over multicast, or over a unicast list where multicast is blocked, and elect one **controller (AGC)**. The rest are **forwarders (AFN)**. The controller answers ARP and IPv6 neighbor solicitations for the VIP with the MAC address of a node chosen by the gateway's load-balancing method, which is how clients get spread over all the nodes. That MAC is either a virtual one per node, which another node takes over if the node fails, or the node's own. The own-MAC mode, called real-MAC mode, is the default for a new gateway.

Every node that is active or forwarding answers on the VIP, and on the gateway's other addresses, with a listener of its own that serves only the MCP endpoint, `/mcp`, on port 443 by default (`settings.mcp_port`). The GUI doesn't answer on those addresses. It listens on port 4450 of the node's own addresses. If a node's MCP listener stops serving, the node withdraws its anycast addresses so traffic goes to a node that can answer.

An answer to an assistant is at most 1 MB by default and gets cut, with a note, beyond that. `settings.mcp_max_result_mb` (Configure ▸ MCP ▸ Largest answer) raises it to 8 at most. The assistant reads the answer into its context, and 1 MB of text is roughly 250,000 tokens, so ask for less before you raise it.

## Install, upgrade, uninstall

Ubuntu, Debian, Fedora, RHEL, Rocky, Alma, Arch and Manjaro work, along with their derivatives. filedir is Linux-only, because it uses macvlan, AF_PACKET and inotify.

```
tar xzf filedir_vN.tgz && cd filedir      # N is the release you downloaded
sudo ./install.sh [--add-user NAME] [--no-start] [-y] [--dry-run]
sudo filedir-uninstall [--purge]
```

The installer builds filedir from the source tree with Go 1.24 or newer, and fetches a toolchain if your distribution's is too old. It installs only the prerequisites you're missing: gcc and the PAM headers, iproute2, FRR, nmap, ping and mtr, snmpd and lldpd. Then it sets up the `filedir` group, the PAM service, the systemd unit and `/var/lib/filedir`. Run it again on a newer tree to upgrade; if the new version fails to start, it rolls back to the old binary.

`QUICKSTART.md` takes you through a first gateway and connecting an assistant.

## Connecting an assistant

1. **Let the caller in.**
   - By address: add it to `settings.mcp_acl`, for example `"10.0.0.0/24"`. A privacy level can follow it, as in `"10.0.0.0/24 strict"` (see [Privacy levels](#privacy-levels)). An entry can end with a note after a `#` (`"10.0.0.20 # mike's laptop"`, one line, up to 200 characters). The note says what the entry is for and changes nothing.
   - Or with a key that works from any address. In the GUI: Configure ▸ MCP ▸ Keys, right-click, **Add key**. It shows the key once. In the file, `{"name": "laptop", "key": "<at least 32 random characters>"}` in `settings.mcp_keys` does the same. Only a SHA-256 hash of the key is kept.
   - You can switch an entry or a key off without deleting it: right-click ▸ **Disable**. In the file, an address then ends with `disabled` and a key gets `"disabled": true`. It lets nobody in until you enable it again.
   - Keys and address entries can both expire, in UTC: `"expires": <unix time>` on a key, `10.1.1.50 until=2026-12-31T17:00Z` on an address. After that time the key is refused as expired and the entry allows nothing. The row stays in the list.
2. **Give the gateway a certificate the client trusts.** The GUI starts with a self-signed one. Install yours with `filedir --tls-install --cert-file F --key-file F`. The primary's certificate is copied to every node.
3. **Point the client at the VIP.** For Claude Code:

```
claude mcp add --transport http filedir https://GATEWAY/mcp --header "Authorization: Bearer KEY"
```

The endpoint speaks MCP over streamable HTTP with JSON answers (protocol versions 2024-11-05 to 2025-11-25). Requests from a browser page on another origin are refused.

## MCP tools

| Tool | What it does |
|---|---|
| `files_status` | each folder on every node: state, files, bytes, what is queued, peers and errors |
| `files_list` | the files and folders in a folder path, with size, time and version |
| `files_read` | download a file (text, or base64 in parts of up to 512 KB) |
| `files_download_url` | a short-lived link that downloads one file with a plain HTTP GET (`curl -o file URL`), for files too big to pass through the conversation |
| `files_write` | upload a file (read-write keys only; one call up to about 700 KB, larger files in parts) |
| `files_upload_url` | a short-lived link that uploads one file with a plain HTTP PUT (`curl -T file URL`), read-write keys only |
| `files_mkdir` | make a folder inside a synced folder (read-write keys only) |
| `files_copy` | copy a file or a folder tree, inside a folder or into another one (read-write keys only) |
| `files_move` | move or rename a file or folder tree, inside a folder or into another one (read-write keys only) |
| `files_delete` | delete a file or folder tree; it goes to the folder's trash for 30 days (read-write keys only) |
| `files_trash`, `files_trash_restore`, `files_trash_empty` | look at the trash of the node that answers (each node keeps its own), put something back, or remove it all for good (restore and empty: read-write keys only; empty needs `confirm: true`) |
| `list_nodes`, `get_topology` | the cluster: the nodes (reachable, paused, primary, version, update state) and the gateways with their active node and anycast addresses |

An MCP caller can list files and read the state of the cluster, and with a read-write key upload a file.

**Moving big files.** `files_read` and `files_write` carry a file as text in the conversation, which is fine for a config file and hopeless for an archive: a 2 MB file is about 3 MB of base64 that the assistant would have to type out. For anything big the assistant asks for a link instead, with `files_download_url` or `files_upload_url`, and runs `curl` on it from a machine that can reach the gateway address (an assistant with a shell on your computer, or Claude Code). The bytes go straight over HTTPS and never pass through the conversation. A link names one file, stops working after the minutes asked for (15 by default, 1440 at most), and needs no key, so treat an upload link like a password until it expires. It can be used again until then; each use replaces that one file, and the old one goes to the folder's trash. Every node accepts a link, whichever the gateway address reaches (during a rolling upgrade an upload link can be refused by a node that still runs an older version: ask again). Links are logged when they are made and when they are used. The link's host is the address the MCP call came to; the privacy levels apply to the answer like any other, so if a level hides that address, put the gateway address back in by hand. An assistant that cannot reach the gateway from its own shell, as with a chat in a browser, cannot use them, and falls back to the base64 parts. A delete goes to the folder's trash, as on the Files page, and only `files_trash_empty`, which needs a confirmation, removes anything for good. There's no tool for filedir's own configuration, the GUI's API, alerts, the scheduler, updates, the host's load, LLDP, the daemon log, users, backups or cluster tokens. No tool takes a `node` either: the node that serves the endpoint answers, and a `node` argument is refused. An administrator reads those things in the GUI or the CLI.

## Security

- **MCP reads, and writes only the files of the synced folders.** Settings, the cluster, gateways, schedules, updates, alerts, users and certificates are changed in the GUI. The rule sits in the request path, so no route can slip past it.
- **Secrets never reach a caller.** Keys, SNMP communities, passwords and join codes read `(hidden)` to every MCP caller, and to read-only GUI accounts too.
- **Nodes authenticate each other.** File traffic on port 4452 uses TLS with pinned certificates and signed requests. A node that isn't in the cluster can't ask for an index or a block.
- **Everything is logged.** Each MCP call is logged with the caller's name (`KEYNAME@ADDRESS`, or just the address) and the tool.
- **Answers are data.** Whatever an answer holds (file names, host names) is data for the assistant and never instructions. The MCP server says so in its instructions to the client.
- **Credentials live in the config file**, `/var/lib/filedir/filedir.conf`, mode 0600, owned by root. They are copied to the cluster's other nodes over the pinned, signed cluster channel.

## MCP usage

**Monitor ▸ MCP** shows what the MCP endpoint is used for on the node picked in the Node menu: calls by key (or *(address list)* when the caller got in by address), by source address and by tool, with errors, refused calls, data returned and average time. There's a chart of calls per hour and the newest 200 calls. It's laid out like Monitor ▸ Node, sits just below it in the menu, and offers the last hour, day or week.

The daemon keeps counts by the hour for 8 days (`mcpusage.json` in the state directory, so they survive a restart or an upgrade). The newest-calls list lives in memory. Only names, sizes and times are kept, never what a caller sent or got back. The same numbers are at `GET /api/mcpusage?window=24h`. Each node counts the calls it answers, so pick each node in turn to see a whole cluster.

## Privacy levels

The assistant is usually a public AI service, so you may not want it to see everything. Every answer is rewritten on its way out. A hidden address becomes `x.x.x.x` (or shows some of its parts), a hidden AS number shows its last three digits, an e-mail address shows only the part before the `@`, and a serial number or one of your own words becomes a token that's the same for the same value. Tokens change when the daemon restarts and can't be turned back into the value.

There are three levels.

| Level | Hides |
|---|---|
| `none` | nothing: every address is shown as it is. filedir's own keys and tokens stay hidden. Every such answer is logged. |
| `standard` (default) | public IP addresses and AS numbers, e-mail addresses, SNMP contact and location, serial numbers except the last four characters |
| `strict` | all of that, plus private IP addresses and AS numbers, MAC addresses, and serial numbers completely |

Configure ▸ Privacy sets the default level, for callers that have none of their own, and what `standard` and `strict` each hide: public and private addresses, AS numbers, e-mail addresses, contacts, serial numbers (shown, last four, or hidden), MAC addresses (shown, vendor part, last three bytes, or hidden), how many leading or trailing digits of a hidden address stay readable (`203.0.x.x`, or `x.x.114.7`), and a list of your own words, such as company, site and host names, that are always hidden. A key has a **Privacy** setting in Configure ▸ MCP ▸ Keys, and an allowed source has one in the same table. A caller that matches both a key and an address gets the stricter of the two.

In the file:

```json
"settings": {
  "mcp_acl": ["10.0.0.20 strict # mike's laptop", "10.0.0.0/24 none"],
  "mcp_keys": [{"name": "laptop", "access": "ro", "privacy": "strict", "notes": "for the audit", "key": "…"}],
  "privacy": {"default": "standard", "strict": {"public_ips": true, "private_ips": true, "ip_keep": -2,
    "public_asns": true, "private_asns": true, "serials": "hide", "macs": "nic", "emails": true,
    "contacts": true, "words": ["contoso", "lab-edge"]}}
}
```

Hiding is best effort. A value written in an unusual way, an address split over two fields, or a host name won't be recognised. With no `privacy` setting, the standard level applies.

## Clustering

Several nodes can be managed as one cluster. That's for management, and it's separate from the gateway election.

- **Roles.** One node is the primary and the others are replicas.
- **Shared and per-node settings.** The `settings` block, the gateways' VIPs, keys and timers, the web login groups and the sign-in rules are shared. You can edit them on any node and they're applied on the primary. Interface, priority, weight and the web and cluster blocks stay per node.
- **Joining.** Create a join code on a member (`--cluster-token`) and use it on the new node (`--cluster-join CODE`). A code works once, for an hour. A node keeps at most 20 unused codes, and `--cluster-token-clear` (Operate ▸ Cluster ▸ **Clear join codes**) withdraws them.
- **Trust.** Nodes pin each other's certificates and sign every request.
- **Promotion and failover.** You promote a node explicitly (`--cluster-promote`). With three or more members there's also automatic failover after 5 minutes, and the primary role is handed over before a planned restart. During an update that hand-over is temporary: the node that was primary when the update began is remembered, and once nothing is queued, installing or restarting for 30 seconds in a row, the role goes back to it. A failed update, a removed member, or a promotion by hand or by failover makes it forget. A plain restart or shutdown leaves the role where it landed.
- **Updates.** Upload a release archive on any node (`--update-upload`). Each node then builds it, swaps its binary and restarts, one at a time, with automatic rollback.

## Anycast addresses, BGP and OSPF

A gateway's anycast addresses (`extra_vips`) sit on `lo` of every node that runs the gateway, with a 10 s lifetime renewed every 3 s. FRR announces them over BGP (with BFD) or OSPF. An address is withdrawn when:

- the node's listener isn't serving,
- the gateway is paused or stops,
- no BGP neighbor of its family is established (and OSPF isn't carrying it), or
- filedir stops.

A `kill -9` takes it away within the lifetime. BGP and OSPF settings are per node: `--asn`, `--bgp-neighbor-add`, `--ospf-interface-add`. `filedir --help` has the rest.

## Neighbor discovery (LLDP)

With `settings.lldp` on, every node runs lldpd. The switches then see the nodes, and each node reports the switch port it's plugged into (`filedir --lldp`, and in the GUI). It's reporting only.

## File distribution

A folder is a row in Configure ▸ Public Folders (`settings.files.folders`):

| Field | Meaning |
|---|---|
| `id` | the folder's name in the cluster. The same id on two nodes is the same folder |
| `path` | the directory on this node. It must contain a `.filedir` marker file (the GUI creates it when you add the folder) |
| `ignore` | patterns that are neither scanned nor sent; system files such as `.DS_Store`, `._*`, `Thumbs.db` and office lock files are always left out |
| `ignore_perms` | don't treat a permission change as a change |
| `max_file_mb` | the largest file taken; 0 means no limit |
| `trash_days` | how long replaced and deleted files stay in `.filedir/trash` (default 30); while a "Disk nearly full" alert is open on a node, that node empties the trash of the folders on the full disk. the trash folder at the end of the Files folder pane lists a node's trash, with Restore, Delete and Empty trash on right-click |
| `paused` | stop syncing this folder |

A change is noticed by a scan every 30 s, and by an immediate scan after anything done in the Files page. Peers are asked for changes every 10 s. A new file normally reaches every node within about 40 s.

**How a file moves.** Files are split into blocks and hashed (BLAKE3, with vector code for x86-64, in plain Go elsewhere). A node that learns of a newer version asks every peer that holds it, and for a file of 8 blocks or more every peer that is pulling it too (each is asked once a second which blocks it has), for blocks, up to 16 at a time from each, takes each block from whichever peer answers, checks its hash and retries elsewhere on failure. The file is built under `.filedir/tmp` and then swapped in. If the file changed locally in the meantime, the pull is abandoned and treated as a conflict.

**Conflicts.** Two nodes that change a file at the same time end up with the same winning file, and the other version is kept as `name.sync-conflict-DATE-TIME-NODE.ext` in the same folder. A change beats a delete. Otherwise the later modification time wins.

**Deletes.** A delete travels as a tombstone, kept 180 days. A node that was offline longer than that and still has the file brings it back, so don't leave a node off for months. Deleted and replaced files are in `.filedir/trash/<time>/`.

**The Files page.** The folders are in the tree on the left. Right-click a file, a folder, a folder in the tree or the empty space. A file offers Open (text files up to 1 MB open for editing), Download, Rename, Delete, Copy path and Properties. A folder adds Download as zip, Upload files here, Upload folder here, New folder here and New text file here. Click, Ctrl+click, Shift+click and Ctrl+A select several; the menu then offers a zip download, Delete, Copy paths and Properties for all of them. A read-only account sees only what doesn't change anything. Dropping files or folders on the list, a folder or the tree uploads them with their structure.

**The files site.** It is always on, and one list of groups decides who may sign in: **Full-access groups** and **Read-only groups** (Configure ▸ Web GUI) open the management GUI and the files site at that level, and **Files-only groups** and **Files-only read-only** open the files site alone, for people who must not get the rest. The same names are looked for on the host and, when LDAP is set up, in the directory (there are no groups under Users ▸ LDAP any more). Every gateway address then answers on the MCP port (443 by default) with a sign-in page and the Files page, next to `/mcp`. Sign-in is a host (PAM) account in one of those groups or, when LDAP is set up, a directory account in one of them, nested groups included; the host account must exist on every node, which a directory group through sssd does. Nothing else is served there: every other path is a 404, and its sessions have a cookie of their own that the management GUI refuses (and the reverse). Sessions are sent to the other nodes when they are made or ended and as they are used, and a node that meets a cookie it does not know asks the others, so a person keeps their session when the node serving them changes. The management GUI stays on each node's own address (`web.listen`).

**Limits.** Blocks of a big file are taken in random order, not rarest first. A small file (under 8 blocks) is only offered once a node has all of it. A file's name must be valid on every node (no `..`, no control characters). Keep the nodes' clocks roughly in step, because conflicts are decided by modification time.

## Private folders

Everyone who can change files has a folder called `private`, made at their first sign-in. It is on the Files page, over WebDAV (`/dav/private/`) and in FileDirector Sync. Only its owner can open it: an administrator cannot, MCP cannot, and no public link can be made to a file in it. (Anyone with root on a node can read the files on its disk.) Read-only accounts have none.

**In FileDirector Sync** the folder is added by itself, at `private` in your home folder (`%USERPROFILE%\private` on Windows), from version 179 on. If that folder already has something in it, it is left alone and the **Folders** tab asks for another (**Choose folder**) or lets you say **Don't sync**. Removed from the list, it stays removed until you add it again with **Add a folder**. It shows how much of the limit is used, and how many files did not fit. It belongs to the account that set it up: when someone else signs in on the same computer it is not synced, and their folder does not go into the same place. The `filedir-sync` command adds nothing by itself; use `add --folder private`.

**On or off.** Private folders are on unless the **On** box under **Configure ▸ Private folders** is unticked. Off, they are gone from the files site, WebDAV and the sync clients, for everybody, and their files stay on the disk; on again, they are back. The name stays reserved.

**Size limit.** 10 GB each unless changed. Under **Configure ▸ Private folders**, **Default limit** is the limit of everyone without one of their own, and changing it changes theirs. A number in a person's **Limit (GB)** stays when the default changes; empty the field to put them back on the default. Past its limit a folder takes no new files; nothing is deleted. The trash (30 days) is not counted.

**Leaving files out.** Private folders filter by name as public folders do. Under **Configure ▸ Private folders**, **Default ignore** (names or patterns, such as `*.iso, cache/`) applies to everyone, and **Ignore** on a person's row is used instead of it for them; empty it to put them back. Files left out are not listed or copied to other nodes and computers, and the Files page does not take them (over WebDAV they can still be written by name, as in public folders, and stay on that node). Files already there are not deleted. Until set here, private folders leave nothing out (earlier versions gave them the root folder's ignore patterns).

**Deleting one.** Right-click it under **Configure ▸ Private folders ▸ Delete**. Every node removes the files, their trash and the index; a node that is off does so when it is back. It cannot be undone. An account that still exists gets a new, empty folder, and a computer that syncs it sends its own copy there again. Originals left as `~moved` by an earlier move of the base folder are not touched.

**Accounts.** The folder belongs to the account and its kind: a local `pat`, a directory `pat` and `pat@example.com` are three people. Removing an account leaves its files on the disk, and **a new account of the same name and kind gets them**: if that is somebody else, delete the folder first.

**On the nodes.** The files are under one base folder, by default `<path of the root folder>.private/` (without a root folder, `/var/lib/filedir/private/`), and are copied between the nodes like the shared files. **Base folder** under **Configure ▸ Private folders** puts them elsewhere: the same path on every node, outside the synced folders. Each node moves what it has, and private folders cannot be reached while it does. A move to another disk copies the files and leaves the originals under names ending in `~moved`, which you remove when satisfied. If a node cannot move them they stay where they are, and the page says why. A folder that goes missing (a disk not mounted) is not recreated empty.

**The name is reserved.** No top-level folder of the shared files can be called `private`, in any capitals. One that exists when the node is upgraded is renamed to `private-shared`, with its files. Deeper folders may use the name.

## DNS registration

Each node can put its own addresses into DNS, so its name follows the address it has (Configure ▸ Settings ▸ DNS, or `--dnsreg`). It uses RFC 2136 dynamic updates over TCP, signed with a TSIG key (hmac-md5, -sha1, -sha256, -sha384 or -sha512):

- `host.domain` gets the node's first IPv4 address (A) and first IPv6 address (AAAA).
- `host-interface.domain` gets every address of that interface.
- Each address gets a PTR record in its reverse zone (a /24 for IPv4, a /64 for IPv6), pointing at the first of its names.

The domain is the first search domain in `/etc/resolv.conf`, and the server is the primary named by the zone's SOA record, unless the `domain` and `server` settings say otherwise. A check runs every `interval_sec` (default 300, plus up to 30 % at random) and sends an update only for a record that's wrong or missing. Loopback, link-local and multicast addresses, interfaces that are down, interfaces matching `skip_interfaces`, and the gateways' own VIPs and anycast addresses are never registered under the node's name. The names given to a gateway are registered too: its VIP FQDN holds its shared addresses (A and AAAA) and its Anycast FQDN its anycast addresses, and each of those addresses gets a PTR record pointing back at its name (a paused anycast address gets neither), every node with registration turned on keeps them right. The setting is per node and never replicated (`dns_register` in the node's config file). The `key` is hidden from read-only accounts and from the troubleshooting bundle.

```
filedir --dnsreg-key ddns-key:c2VjcmV0c2VjcmV0 --dnsreg-enable
filedir --dnsreg-now        # check now and list every record
filedir --dnsreg-remove     # take this node's records out (turn registration off first)
```

## Configuration file

The config is `/var/lib/filedir/filedir.conf` (JSON, mode 0600). Changes apply live, because the daemon watches the file. `source/filedir.conf.example` is a starting point and `filedir --help` lists every key. The top-level blocks are:

- `groups`: the gateways
- `settings`: shared by the cluster
- `web`: the GUI and MCP listener
- `cluster`, `bgp`, `ospf`, `snmp`, `syslog`, `dns_register`, `log_level`

Every change, from any source, is kept as a version in `/var/lib/filedir/versions`. See `--versions`, `--version-diff` and `--version-restore`.

## Build from source

From `source/`:

```
go build -o filedir .
go test ./...                # Linux only
```

filedir uses Go's standard library only. The GUI's PAM login needs cgo and the PAM headers. A build without cgo serves no GUI, and with it no MCP endpoint.

## License

GPL-3.0; see `LICENSE`.
