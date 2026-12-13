# Devices reach the Gateway over Cloudflare Tunnel, with browser-wrapped upload keys

Devices reach the Gateway through Cloudflare Tunnel, authenticated by Cloudflare Access, instead of over Tailscale. This supersedes [ADR-0003](./0003-tailscale-not-cloudflare-for-device-access.md). We chose it because the rest of the home lab already runs behind Cloudflare, and because it lets a browser on any machine reach the drive with no app to install.

Cloudflare's proxy ends TLS at its edge, so it can read anything sent in plaintext. To keep file contents out of its reach, the browser encrypts each upload itself:

- The browser makes a fresh random 256-bit **Upload Key**, encrypts the file's chunks with it using the `seal` format (compiled to WebAssembly), and wraps the Upload Key with HPKE (`crypto/hpke`) to the Gateway's transport public key.
- The HPKE suite is fixed: KEM `MLKEM768X25519`, KDF `HKDFSHA256`, AEAD `AES256GCM`. ML-KEM hybridised with X25519 resists a quantum computer decrypting recorded traffic later, and a flaw in either algorithm alone exposes nothing, matching [ADR-0004](./0004-symmetric-only-double-layer-format.md).
- The Gateway unwraps the Upload Key, decrypts, and re-seals under its own Data Key as before. The Gateway still holds the Master Key and still Unlocks ([ADR-0002](./0002-gateway-encrypts-not-devices.md), [ADR-0005](./0005-telegram-session-sealed-under-master-key.md)), so thumbnails, previews and search keep working on the Gateway. Only what is stored stays symmetric-only; HPKE is used for transport and never appears in the stored format.
- The Gateway's transport key pair is derived from the Master Key (HPKE `DeriveKeyPair`), so there is no new secret to store and a Locked Gateway cannot receive uploads. `keepsafe init` shows the public key's fingerprint, and the browser pins it the first time it connects.
- Uploads go in chunks well under Cloudflare's 100 MB request limit.
- The Gateway verifies the Cloudflare Access token on every request (signature, audience, expiry, and an email equal to the Owner's login). It does not trust the header alone.

## What this does not protect against

- **A Cloudflare that actively tampers.** The page and the WebAssembly are served through Cloudflare, so a malicious or compromised Cloudflare could serve code that skips the wrapping, or swap the Gateway's public key before it is pinned. This design protects against recording and later decryption, not against live tampering. Native apps ([phase 2](https://github.com/mnp-gh/keepsafe/milestones)) can pin keys and do not have this gap.
- **Metadata.** Cloudflare still sees request URLs, sizes and timing. Filenames and folder structure must travel inside the encrypted payload.
- **Authentication is classical.** The Access token and the fingerprint check are not post-quantum. That matters only to an attacker forging them live, not to recorded data.

## Considered Options

- **Keep Tailscale ([ADR-0003](./0003-tailscale-not-cloudflare-for-device-access.md))**: nothing is exposed to a third party, but every Device needs the app and a browser on a machine the Owner does not control cannot reach the drive.
- **Cloudflare Tunnel with plaintext in transit**: simplest, but Cloudflare could read every file.
- **A key sent by the server, or derived from a CSRF token**: rejected, because the key travels through Cloudflare and so does not hide anything from it.
- **The Signal protocol**: fits the shape, but its ratcheting state, its library situation and its design for long message streams are far heavier than a one-shot upload needs. HPKE does the one job we need.
- **Cloudflare WARP private network or Tailscale Funnel**: still a client app, or a public exposure with its own trade-offs; not pursued.

## Consequences

- The tsnet listener and the tailnet WhoIs check are removed, and with them the `tailscale.com` dependency. `RequireOwner` stays, with a lookup that verifies the Access token.
- Access authenticates with a cookie, so state-changing requests also need CSRF protection. A CSRF token is for that, and is not an encryption key.
- The browser needs the `seal` and HPKE code compiled to WebAssembly, and a pinned Gateway key. The first pairing of a Device is the moment the trust gap above matters most.
- The ML-KEM codepoints for HPKE are newer than RFC 9180. We pin the suite here and use only the standard library; known-answer tests guard against a wrong implementation.

## Open questions

- A per-file word, derived in the browser and never sent, as an extra lock (minimum strength, and whether its thumbnail is sealed under the word or the Master Key).
- Whether filenames are chosen at upload and encrypted in the same payload.
