# Sync API

For a program that keeps a folder on a person's computer the same as a filedir folder. It is served by the files site (the gateway addresses, HTTPS). The client is in `source/client` (see the README).

## Signing in

`POST /api/sync/token` with `{"username", "password", "device"}` answers `{"data": {"token", "user", "read_only"}}`. A name with `@` is a single sign-on account and is refused here. Send the token as `Authorization: Bearer <token>` from then on and do not keep the password (unless `recheck_seconds` says otherwise, below). When an answer has an `X-Filedir-Token` header, keep that token instead of the old one. `401` means sign in again.

The same accounts and groups as the Files page; single sign-on accounts sign in through a browser (below). A directory (LDAP) account works with or without a directory service account. Without one the server cannot ask the directory about the account later, so the answer to the sign-in also has `recheck_seconds` (four hours): the token is not renewed and stops working after that, and the program signs in again with the password to go on. A program that cannot keep the password safely asks the person again. A token ends:

- after 90 days without use (four hours after the sign-in where `recheck_seconds` was given);
- at `POST /api/sync/signout`;
- when the account's password is changed or the account is deleted under Users;
- for an account of the host: when it is locked, expired, or its password was changed on a later day than the sign-in (by any tool);
- within a minute of the account leaving the files groups.

A password changed only in a directory does not end it.

### Single sign-on

For a program on the same computer as the person's browser:

1. `GET /api/sync/providers` answers `{"data": {"providers": [names]}}`.
2. The program listens on `127.0.0.1:PORT`, makes a random `verifier` and `state`, and opens `/api/sync/sso?port=PORT&challenge=C&state=S&device=NAME` in the browser, where `C` is the unpadded base64url SHA-256 of `verifier`.
3. After the person signs in, the browser is sent to `http://127.0.0.1:PORT/?code=…&state=S`.
4. `POST /api/sync/sso/token` with `{"code", "verifier", "device"}` answers as `/api/sync/token` does. The code lasts two minutes.

The provider needs the same redirect address as for the files site, `https://<host>/api/sso/callback`. Who may sign in, and whether read-only, is the SSO user list. Such a token is not renewed and ends 30 days after the sign-in, since the server cannot ask the provider about the account; it also ends at sign-out, and within a minute of the person leaving the list.

## Revision

A file is known by its revision, made from its content: SHA-256 over the size (8 bytes, big-endian) followed by the block hashes, in hex. Blocks are those of `filesync.HashBlocks`. A folder's revision is `dir`, nothing there is the empty string.

## Reading

| Call | Answer |
|---|---|
| `GET /api/sync/folders` | the folders, their ignore patterns and size limits, and whether this account is read-only. A folder with `private: true` is the account's own: its `id` is `private`, `owner` names the account, and `used` and `limit` are bytes. A client must not sync a directory it set up for one `owner` with another. A write past the limit answers `507` |
| `GET /api/sync/changes?folder=&cursor=&path=&limit=` | `entries`, `cursor`, `more`, `reset`. No cursor: everything. `path` (repeatable) keeps only those subfolders. Gzip when asked for |
| `GET /api/sync/blocks?folder=&path=` | `rev`, `size`, `blocks` (offset, size, hash) |
| `GET /api/sync/file?folder=&path=` | the file. `Range` fetches a part; with `If-Match: "<rev>"` a changed file answers `412` |

Keep the cursor only after the entries of that answer are applied. A cursor belongs to one node: another node, a rebuilt index or a cursor too old answers `reset: true` with everything. After a reset, delete only what an entry says is `deleted`: a node that is still catching up lacks files. When the selection of subfolders grows, start without a cursor.

## Writing

Every write names what the client last saw (`base`). If the server has something else, the answer is `409` with `rev`, and nothing is changed.

| Call | Body |
|---|---|
| `POST /api/sync/upload/put?folder=&path=&base=&rev=` | a whole file of up to 8 MiB as the body: begin, the bytes and finish in one request. `413`: larger. `503`: it is being sent already. Offered when `folders` answers `put: true` |
| `POST /api/sync/upload/begin` | `{folder, path, size, base, rev}`: `rev` of what is being sent. Answers `id` and `offset`, or `done` when it is there already |
| `POST /api/sync/upload/chunk?id=&offset=` | the next bytes |
| `POST /api/sync/upload/zchunk?id=&offset=` | `chunk` with a gzip body; `offset` counts the file's own bytes |
| `POST /api/sync/upload/zput?folder=&path=&base=&rev=&size=` | `put` with a gzip body; `size` is the file's |
| `POST /api/sync/upload/finish` | `{id}`. `409` with `offset`: not all here; `409` with `rev`: changed on the server; `422`: what arrived is not `rev` |
| `POST /api/sync/mkdir` | `{folder, path}` |
| `POST /api/sync/delete` | `{folder, path, base}`. A folder (`base: "dir"`) only when nothing synced is left in it |
| `POST /api/sync/rename` | `{folder, from, to, base}`; `to` must be free |

Any of these may be sent again when its answer was lost. An upload is taken up by calling `begin` again with the same body: `offset` says where to go on. What arrived of a `put` that broke off is part of the same upload. A node that has no `put` answers it `404`.

**Release.** `folders` answers `version`, the server's release.

**Client builds.** A folder `FileDirector_Clients` (any case) at the top of a synced folder is read-only to this API: every write into it answers `403`. Clients update themselves from it and leave it out of syncing.

**Compression.** `zput` and `zchunk` are offered when `folders` answers `gzip: true`; a node without them answers `404` or `405`. `GET /api/sync/file` with `gzip=1` and `Accept-Encoding: gzip` may answer with `Content-Encoding: gzip` (`206` and `Content-Range` for a `Range` of the form `bytes=n-`), unless the file would hardly shrink. Speed limits count the compressed bytes. Uploads are held by one node; on another the upload starts over. What is replaced or deleted goes to the folder's trash. Ignored names are refused.

On `429` or `503` wait as `Retry-After` says.
