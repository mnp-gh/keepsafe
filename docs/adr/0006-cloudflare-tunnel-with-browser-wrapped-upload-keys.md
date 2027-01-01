# Devices reach the Gateway over Cloudflare Tunnel, with a browser-wrapped Session Secret

Devices reach the Gateway through Cloudflare Tunnel, authenticated by Cloudflare Access, instead of over Tailscale. This supersedes [ADR-0003](./0003-tailscale-not-cloudflare-for-device-access.md). We chose it because the rest of the home lab already runs behind Cloudflare, and because it lets a browser on any machine reach the drive with no app to install.

Cloudflare's proxy ends TLS at its edge, so it can read anything sent in plaintext, in either direction. To keep file contents out of its reach, the browser and the Gateway share a **Session Secret** that Cloudflare never sees, and every file travels encrypted under keys derived from it:

- At the start of a session the browser makes a random 256-bit Session Secret and wraps it with HPKE (`crypto/hpke`) to the Gateway's transport public key, binding the Owner's Access identity in the HPKE `info`. The Gateway unwraps it and holds it in pinned memory (`guard`) for the session.
- The HPKE suite is fixed: KEM `MLKEM768X25519`, KDF `HKDFSHA256`, AEAD `AES256GCM`. ML-KEM hybridised with X25519 resists a quantum computer decrypting recorded traffic later, and a flaw in either algorithm alone exposes nothing, matching [ADR-0004](./0004-symmetric-only-double-layer-format.md).
- **Uploads:** the browser encrypts each of a file's Upload Parts with the `seal` format (compiled to WebAssembly) under a key derived from the Session Secret with HKDF, using a label for the direction and the object. The Gateway decrypts and re-seals under its own Data Key as before.
- **Downloads:** the Gateway encrypts the stream with `seal` under a key derived the same way (a different direction label), and the browser decrypts it in WebAssembly. Ranges work because `seal` reads by segment.
- Because only the Gateway can unwrap the Session Secret, data that opens under a derived key is also authenticated: a Cloudflare that tampers with or forges content in either direction makes it fail to open. The request path and object or Version identifier go in as associated data, so a valid response cannot be swapped for another or replayed against a different object.
- A session ends on logout, after an expiry, or when the Gateway Locks or restarts. Lock wipes every Session Secret. Compromise of one Session Secret exposes that session only; compromise of the Gateway's transport private key (derived from the Master Key) exposes wrapped Session Secrets, but that already means the Master Key is lost.
- The Gateway still holds the Master Key and still Unlocks ([ADR-0002](./0002-gateway-encrypts-not-devices.md), [ADR-0005](./0005-telegram-session-sealed-under-master-key.md)), so thumbnails, previews and search keep working on the Gateway for ordinary files. Only what is stored stays symmetric-only; HPKE is used for transport and never appears in the stored format.
- The Gateway's transport key pair is derived from the Master Key (HPKE `DeriveKeyPair`), so there is no new secret to store and a Locked Gateway cannot receive sessions. `obsignet init` shows the public key's fingerprint, and the browser pins it the first time it connects.
- Uploads go in Upload Parts well under Cloudflare's 100 MB request limit. The Gateway cuts its own Chunks for Telegram afterwards, so the two sizes are independent.
- The Gateway verifies the Cloudflare Access token on every request (signature, audience, expiry, and an email equal to the Owner's login). It does not trust the header alone.
- An optional File Password, at least 8 characters, is derived in the browser with Argon2id, then scrypt, and never sent. It is an inner layer, so the Gateway cannot read a password-protected file; the browser decrypts it, and remembers the password in memory for the session. A forgotten File Password cannot be recovered, even with the Recovery Phrase. Adding, changing or removing one saves a new Version; earlier Versions keep their old protection until they Expire.

## What this does not protect against

- **A Cloudflare that actively tampers.** The page and the WebAssembly are served through Cloudflare, so a malicious or compromised Cloudflare could serve code that skips the wrapping, or swap the Gateway's public key before it is pinned. This design protects against recording and later decryption, not against live tampering. Native apps ([phase 2](https://github.com/mnp-gh/obsignet/milestones)) can pin keys and do not have this gap.
- **Metadata.** Cloudflare still sees request URLs, sizes and timing. Filenames and folder structure must travel inside the encrypted payload.
- **Authentication is classical.** The Access token and the fingerprint check are not post-quantum. That matters only to an attacker forging them live, not to recorded data.

## Considered Options

- **Keep Tailscale ([ADR-0003](./0003-tailscale-not-cloudflare-for-device-access.md))**: nothing is exposed to a third party, but every Device needs the app and a browser on a machine the Owner does not control cannot reach the drive.
- **Cloudflare Tunnel with plaintext in transit**: simplest, but Cloudflare could read every file.
- **HPKE to a browser public key for each download**: protects confidentiality, but plain HPKE does not authenticate the sender, so a tampering Cloudflare could feed the browser forged files. The shared Session Secret gives authenticity as well.
- **A key sent by the server, or derived from a CSRF token**: rejected, because the key travels through Cloudflare and so does not hide anything from it.
- **The Signal protocol**: fits the shape, but its ratcheting state, its library situation and its design for long message streams are far heavier than a one-shot upload needs. HPKE does the one job we need.
- **Cloudflare WARP private network or Tailscale Funnel**: still a client app, or a public exposure with its own trade-offs; not pursued.

## Consequences

- The tsnet listener and the tailnet WhoIs check are removed, and with them the `tailscale.com` dependency. `RequireOwner` stays, with a lookup that verifies the Access token.
- Access authenticates with a cookie, so state-changing requests also need CSRF protection. A CSRF token is for that, and is not an encryption key.
- The browser needs the `seal` and HPKE code compiled to WebAssembly, and a pinned Gateway key. The first pairing of a Device is the moment the trust gap above matters most.
- The ML-KEM codepoints for HPKE are newer than RFC 9180. We pin the suite here and use only the standard library; known-answer tests guard against a wrong implementation.

## Settled in M4

- **Session lifetime and rotation.** A session ends when the Cloudflare Access session ends, on logout, or when the Gateway Locks or restarts. It is not rotated while it lasts. The browser opens one with `POST /session`, whose body is the wrapped Session Secret and whose reply is a random session ID; every later request names the session in the `X-Obsignet-Session` header, and must come from the same Access email. The session expires at the `exp` of the Access token that opened it, and `DELETE /session` is logout. All Session Secrets share one pinned memory page of 128 slots; opening a session when it is full ends the least recently used one. An unknown, expired or ended session gets `401`, and the browser opens a new one.
- **Page reloads.** The Session Secret lives only in the tab's memory, never in browser storage, so a reload starts a new session. Resumable uploads still resume across it, because the Gateway opens and re-seals each Upload Part as it arrives, so one upload can be made of Upload Parts from different sessions.
- **Every body is sealed, not only file contents.** Folder listings, names, renames and Trash views are as revealing as file bytes, so every request and response body is sealed under the session, except `/status`, `/transport-key`, `/identity` (the Owner's Access email, which the browser binds when wrapping), the web app's own files, the Unlock request ([ADR-0008](./0008-unlock-through-cloudflare-with-an-unlock-key.md)) and `POST /session`'s reply, the session ID, which travels in a plain header anyway. URLs carry only Entry and Version IDs.
- **Bodies are bound to their request.** The browser gives each request a random ID in `X-Obsignet-Request`. Its body is sealed under the session's upload key for that ID and opens only for that method and path; the response is sealed under the download key for the same ID, so it opens only as the answer to that request. A replayed request still has to fit the drive as it is now.
- **Pinning.** The browser pins the transport key's and the Unlock Key's fingerprints on first use, in `localStorage`, and a changed fingerprint is a hard error. Clearing site data drops the pins, so the next visit is a first use again, with the trust gap above.
- **Downloads** are `GET /entries/{entry}/versions/{version}` with a single `Range: bytes=a-` or `bytes=a-b` (none means from 0). Each response holds at most 8 MiB of plaintext, sealed fresh as its own object for the session, bound to the request path, the Version ID and where its range starts, and the browser asks again for the rest. Its plaintext range and the Version's size travel in `X-Obsignet-Range: start-end/size`, and the status is `200`, never `206`, so no proxy reasons about a `Content-Range` that counts different bytes from the body.
- **Uploads use a small tus subset** (create, offset, Upload Part), implemented in the Gateway. The creation request has a sealed body that carries the name, parent, base Version, thumbnail, size and the Owner's choice on a name clash. `Upload-Metadata` is never used, and the Gateway decides an upload is complete from the sealed size, not from the plaintext `Upload-Length`. Each Upload Part's associated data is its upload ID and byte offset, so a Part opens only where it was sealed for, whichever session sealed it. The Gateway refuses any Upload Part over 100 MB (100,000,000 bytes). The routes are `POST /uploads` (sealed creation body; `201` with `Location: /uploads/{id}`, or `200` when there is nothing to send), `HEAD /uploads/{id}` and `PATCH /uploads/{id}`, both using `Upload-Offset`, and `DELETE /uploads/{id}` (tus termination), which the browser sends when the Owner cancels, freeing the upload's Staging space at once (#325). Uploads in progress live in memory: Lock or a restart deletes them, as does 24 hours without a Part, and the browser starts again.
- **The Files API is REST-style**, one route per resource. URLs therefore show Cloudflare which kind of operation happened and on which Entry ID, though never a name or contents. We accept that for simpler routes and debugging. Folder listings are paged by a cursor (last name and Entry ID, and whether it is a folder) that travels in the sealed body, so listings are `POST /entries/{id}/children` and `POST /trash`; pages are sorted folders first, then by case-folded NFC name, and hold 200 Entries unless the browser asks for up to 1000. A change that doesn't fit the drive (a folder moved into itself, a Purge outside the Trash) gets `409`. The routes: `children`, `folders`, `rename`, `move`, `restore` and `purge` under `/entries/{id}`, `DELETE /entries/{id}` (to the Trash), `POST` and `DELETE /trash` (list, Empty Trash), `GET /entries/{id}/versions`, `POST /entries/{id}/versions/{v}/restore`, and `PUT` / `DELETE /entries/{id}/mirror`; `root` stands for the drive's root.

## Settled for File Passwords, names, thumbnails and media (#21, #67)

- **Names** are readable by an Unlocked Gateway. They travel only in sealed bodies and are stored only in the Journal, sealed under the Master Key, never in URLs or object names. The Gateway needs them to detect clashes, sort listings, pick Keep Both names and name Conflict Copies. A password-protected file's name is handled like any other. A name may not hold control characters, nor the marks, embeddings, overrides and isolates that change the direction text is shown in (#203). Other format characters, such as zero-width joiners, stay, because emoji and some scripts need them.
- **The File Password layer** (`internal/protect`, run in the browser's WebAssembly, in a Web Worker so it never blocks the page):
  - A protected file starts with a 30-byte header: `KSFP`, format `2`, the Argon2id cost (memory in KiB (4 bytes), passes (1), lanes (1)), the scrypt cost (log2 N, r, p, 1 byte each) and a 16-byte salt.
  - A `seal` object follows under the key scrypt(Argon2id(File Password, salt), salt). Each guess pays for both, so a break of either function still leaves the other's cost (#175). Its Context names only the purpose (`file-password`).
  - Argon2id costs 19 MiB and 2 passes with 1 lane; scrypt N=2^14, r=8, p=1. Together about 2 s on an iPhone 16 in the Web Worker, with the page still responsive. A header asking for more than 256 MiB or 16 passes of Argon2id, more than 256 MiB of scrypt memory (128·N·r) or p above 16 is refused, so a forged header can't make the browser run out of memory.
  - The browser offers a generated File Password: 12 characters from a 57-symbol alphabet, about 70 bits, beyond guessing at this cost. A typed one needs at least 8 characters; a short typed one is far easier to guess than a generated one.
  - Format 1 files, protected before #175, keep opening: Argon2id alone, with 4-byte passes and no scrypt fields, in the same 30 bytes. Setting or changing a File Password writes format 2.
  - The browser seals and opens runs of segments directly, so an upload resumes from any Upload Part and media reads any range.
  - The Gateway stores only a `protected` flag on the Version, which shows in listings and Versions. It never sees the password or the plaintext.
  - **Limit:** the Context names only the purpose, because the browser seals before the Gateway assigns a Version. A compromised Gateway could therefore swap the contents of two protected files that share a password. It still can't read or forge either one.
- **Thumbnails:**
  - The browser makes them (JPEG, at most 64 KB) for unprotected images and video only. The Gateway refuses a thumbnail on a protected upload, because a thumbnail sealed under the Master Key would show the Gateway a copy of what the password protects.
  - A thumbnail is a small object in the Content Store, sealed under its Version's Data Key and referenced from the Version's Journal Record. Expire, Purge and dedup treat it like a Chunk, but a missing thumbnail doesn't mark a Version Damaged.
  - The browser fetches each one lazily with `GET /entries/{id}/versions/{v}/thumbnail`, sealed like a download from 0, for Staged and Stored Versions. The route answers 404 when there is none.
  - A Stored Version without one can get one later (#339). When its row comes near the screen, the Owner's browser reads it, makes the thumbnail and sends it with `PUT /entries/{id}/versions/{v}/thumbnail`. The Gateway seals it under the Version's Data Key, puts it in the Content Store and records a `thumbnail` Change, which every Version sharing those Chunks takes. A Version that already has one keeps it. A protected Version is refused, and so is anyone but the Owner.
- **Media** plays through the Service Worker. A `<video>` or `<audio>` element plays a worker URL, and the worker passes each Range request to the page. The page fetches and decrypts just that range, File Password layer included, so seeking works for any format the browser plays. "No download button" is a UI choice only: whatever plays in a browser can be captured.

## Update (#196, 2026-12-17)

The Gateway no longer reads an Upload Part into memory before checking it:

- **Limit:** a Part may be at most one whole sealed Part as the browser makes it (16 MiB of plaintext), not 100 MB. A `PATCH` without `Content-Length` gets `411`.
- **Checked first:** the session, the upload and its offset are checked before any of the body is read.
- **Streamed:** the Part is opened one authenticated 64 KiB segment at a time and written to Staging as it arrives. If it breaks off or a segment fails to open, the segments before it are kept and the offset moves past them. The browser already resumes from the offset `HEAD` reports.
- **Budget:** across every session, the Gateway takes at most 128 MiB of sealed Part bytes at once, counted from `Content-Length`. Past that it answers `503` with `Retry-After: 5`, and the browser waits and retries without counting it as a failure.

## Update (#200, 2026-12-17)

The 128 session slots are no longer one shared pool where anyone's new session can end anyone else's:

- **Owner's share:** 8 slots are the Owner's alone. Guests share the other 120.
- **Cap per identity:** each identity holds at most 8 sessions. Opening a ninth ends that identity's own least recently used session. Only when the Guests' share is full does a Guest's new session end the least recently used Guest session.
- **Rate limit:** each identity, the Owner included, may open 10 sessions a minute. Past that, `POST /session` answers `429` with `Retry-After`.
- **Logout (#201):** `DELETE /session` ends a session only if it belongs to the caller's Access email.

## Update (#247, 2026-12-19)

- **Two transport key pairs on a two-root drive (ADR-0016).** They're random, not derived from a Master Key, and kept on disk sealed: `transport-a` with AES-256-GCM alone under a key from Master Key A, and `transport-b` with XChaCha20-Poly1305 alone under one from B. They're made at `obsignet init`, or at the first Unlock after phrase B is added. `GET /transport-key` serves A's public key, then B's. One fingerprint over both is pinned.
- **Two export-only HPKE exchanges per session**, one with each pair. Nothing random is sent. The Session Secret is the two exports, 64 bytes: transit AES-256-GCM keys come from A's half (`keepsafe/v3/session-secret/aes`), XChaCha20-Poly1305 keys from B's (`/xchacha`). Since #309 both exchanges use the SHAKE256 KDF and per-object keys come from HKDF-SHA3-512, so no SHA-256 stands under a session's traffic. A third export from each seals a short confirmation, so the Gateway refuses a handoff made with other keys or for another identity. Breaking one cipher, or stealing one private key, opens no recorded session.
- **A two-root Gateway refuses single-key handoffs.** A drive not yet migrated keeps its derived pair and the single exchange.
- Every browser re-pins once after migration, as after `obsignet unlock-key rotate`.

## Notes (#418)

- **Content Security Policy.** The web app's files allow only the app's own scripts (and its WebAssembly), so no other script runs beside the Session Secret. They allow `blob:` images and media because thumbnails and camera captures are made by the page itself from decrypted bytes. Every other response gets `default-src 'none'`: nothing the API returns should ever run or be framed. `Permissions-Policy` allows the microphone as well as the camera, because the camera records sound.
- **App caching.** Vite names the files under `/assets/` by their content, so they never change and are cached for a year as immutable. Every other app file is checked on each load, so a new build is picked up.
- **Unknown errors are `502`.** A Vault error the Gateway doesn't know came from the Storage Backend or an account, so it answers `502 Bad Gateway`.
- **`POST /copies` answers `202`**, because the copy is Stored in the background.
- **No write timeout.** The HTTP server limits how long headers and bodies take to arrive and how long an idle connection stays open (#210), but sets no write timeout, so a slow download isn't cut off.

## Notes (#418)

- **The healthcheck counts a refusal as healthy.** Docker's healthcheck runs `obsignet health`, a subcommand of the Gateway's own binary because the image is distroless and has no curl. It asks the Gateway's own listener for a page. Any answer below 500 counts, a login refusal included: the server is up and serving.
