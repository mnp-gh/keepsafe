# The Owner Unlocks through Cloudflare, wrapping the Recovery Phrase to an on-disk Unlock Key

A Locked Gateway has no Master Key, so it has no transport key pair ([ADR-0006](./0006-cloudflare-tunnel-with-browser-wrapped-upload-keys.md)) and a browser cannot wrap anything to it. Sending the Recovery Phrase through Cloudflare as it is would hand Cloudflare the Master Key. Instead, `obsignet init` makes a second, random HPKE key pair, the **Unlock Key**, that is not derived from the Master Key and whose private half is kept on the Gateway's disk unsealed. The browser pins its fingerprint on first use, as it does the transport key's, and wraps the Recovery Phrase to it with HPKE (the ADR-0006 suite, the Owner's Access identity in `info`). The Unlock Key does nothing else.

We chose this so the Owner can Unlock from any browser after a restart, not only from home.

(Superseded in part by [ADR-0016](./0016-two-independent-roots-one-per-cipher-layer.md): a migrated drive has two Recovery Phrases, and the browser wraps both together to the Unlock Key.)

## What this does not protect against

- **The Gateway's disk plus recorded traffic.** Whoever holds the Unlock Key's private half and a recording of an Unlock request gets the Master Key. The Gateway runs on a rented VM, so this is the VM provider and Cloudflare together, or anyone who has compromised both. Either one alone learns nothing. The Unlock Key is ML-KEM hybridised, so a future quantum computer does not open recorded Unlocks without the disk.
- **A Cloudflare that actively tampers**, exactly as in ADR-0006: it could serve a page that sends the phrase elsewhere.

## Considered Options

- **Unlock only from the home network or the control socket**: nothing about the phrase ever reaches Cloudflare, but after a power cut or reboot the drive stays offline until the Owner is at home.
- **The Recovery Phrase in plaintext through Cloudflare**: Cloudflare would hold the Master Key.
- **An Unlock Key sealed under something the Owner types**: any such secret is either the Recovery Phrase itself (which is what we are trying to send) or a second password the Owner must remember, for little gain over the disk-plus-recording risk above.

## Consequences

- `obsignet init` prints two fingerprints, and the browser pins both. A changed fingerprint is a hard error, not a warning.
- A Locked Gateway serves the Unlock Key's public half at `GET /unlock-key`.
- `POST /unlock` accepts only a wrapped phrase, bound to the email in the verified Access token.
- `obsignet unlock` on the Gateway host still Unlocks with a plain phrase, over the local control socket, which never passes through Cloudflare.
- Replacing the Unlock Key (for example after a suspected disk leak) needs every browser to re-pin it; doing so is an Owner action, `obsignet unlock-key rotate` on the Gateway host, never automatic.

## Update (#247, 2026-12-19)

- **Two Unlock Keys on a two-root drive (ADR-0016):** today's `unlock-key` is A, and `unlock-key-b` is made at `obsignet init` or the first Unlock after phrase B is added. Both are unsealed, since a Locked Gateway must use them. `GET /unlock-key` serves A's public key, then B's, and one fingerprint over both is pinned.
- **The browser runs an export-only HPKE exchange with each Unlock Key.** It seals both Recovery Phrases with seal format 2: the AES-256-GCM layer under A's export (`keepsafe/v3/recovery-phrases/aes`, SHAKE256 KDF since #309), the XChaCha20-Poly1305 layer under B's. Once Unlock Key B exists, a single-key handoff is refused.
- `obsignet unlock-key rotate` replaces both together.

## Notes (#418)

- **Wrong guesses back off per caller.** After each one the caller waits 1 s, then 2 s, 4 s and so on, up to 15 minutes. A phrase that can't be recovered (unwrapped, opened or parsed) counts as a wrong guess, just like a wrong phrase, so a malformed request gains an attacker nothing. Typing phrase C shares the same wait.
