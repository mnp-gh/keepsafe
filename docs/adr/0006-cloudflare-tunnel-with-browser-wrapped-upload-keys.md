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
- The Gateway's transport key pair is derived from the Master Key (HPKE `DeriveKeyPair`), so there is no new secret to store and a Locked Gateway cannot receive sessions. `keepsafe init` shows the public key's fingerprint, and the browser pins it the first time it connects.
- Uploads go in Upload Parts well under Cloudflare's 100 MB request limit. The Gateway cuts its own Chunks for Telegram afterwards, so the two sizes are independent.
- The Gateway verifies the Cloudflare Access token on every request (signature, audience, expiry, and an email equal to the Owner's login). It does not trust the header alone.
- An optional File Password, at least 10 characters, is derived in the browser with Argon2id and never sent. It is an inner layer, so the Gateway cannot read a password-protected file; the browser decrypts it, and remembers the password in memory for the session. A forgotten File Password cannot be recovered, even with the Recovery Phrase. Adding, changing or removing one saves a new Version; earlier Versions keep their old protection until they Expire.

## What this does not protect against

- **A Cloudflare that actively tampers.** The page and the WebAssembly are served through Cloudflare, so a malicious or compromised Cloudflare could serve code that skips the wrapping, or swap the Gateway's public key before it is pinned. This design protects against recording and later decryption, not against live tampering. Native apps ([phase 2](https://github.com/mnp-gh/keepsafe/milestones)) can pin keys and do not have this gap.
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

- **Session lifetime and rotation.** A session ends when the Cloudflare Access session ends, on logout, or when the Gateway Locks or restarts. It is not rotated while it lasts. The browser opens one with `POST /session`, whose body is the wrapped Session Secret and whose reply is a random session ID; every later request names the session in the `X-Keepsafe-Session` header, and must come from the same Access email. The session expires at the `exp` of the Access token that opened it, and `DELETE /session` is logout. All Session Secrets share one pinned memory page of 128 slots; opening a session when it is full ends the least recently used one. An unknown, expired or ended session gets `401`, and the browser opens a new one.
- **Page reloads.** The Session Secret lives only in the tab's memory, never in browser storage, so a reload starts a new session. Resumable uploads still resume across it, because the Gateway opens and re-seals each Upload Part as it arrives, so one upload can be made of Upload Parts from different sessions.
- **Every body is sealed, not only file contents.** Folder listings, names, renames and Trash views are as revealing as file bytes, so every request and response body is sealed under the session, except `/status`, `/transport-key`, the Unlock request ([ADR-0008](./0008-unlock-through-cloudflare-with-an-unlock-key.md)) and `POST /session`'s reply, the session ID, which travels in a plain header anyway. URLs carry only Entry and Version IDs.
- **Pinning.** The browser pins the transport key's and the Unlock Key's fingerprints on first use, in `localStorage`, and a changed fingerprint is a hard error. Clearing site data drops the pins, so the next visit is a first use again, with the trust gap above.
- **Downloads** are `GET /entries/{entry}/versions/{version}` with a single `Range: bytes=a-` or `bytes=a-b` (none means from 0). Each response holds at most 8 MiB of plaintext, sealed fresh as its own object for the session, bound to the request path, the Version ID and where its range starts, and the browser asks again for the rest. Its plaintext range and the Version's size travel in `X-Keepsafe-Range: start-end/size`, and the status is `200`, never `206`, so no proxy reasons about a `Content-Range` that counts different bytes from the body.
- **Uploads use a small tus subset** (create, offset, Upload Part), implemented in the Gateway. The creation request has a sealed body that carries the name, parent, base Version, thumbnail, size and the Owner's choice on a name clash. `Upload-Metadata` is never used, and the Gateway decides an upload is complete from the sealed size, not from the plaintext `Upload-Length`. Each Upload Part's associated data is its upload ID and byte offset, so a Part opens only where it was sealed for, whichever session sealed it. The Gateway refuses any Upload Part over 100 MB.
- **The Files API is REST-style**, one route per resource. URLs therefore show Cloudflare which kind of operation happened and on which Entry ID, though never a name or contents. We accept that for simpler routes and debugging. Folder listings are paged by a cursor (last name and Entry ID) that travels in the sealed body.
