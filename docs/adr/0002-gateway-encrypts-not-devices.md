# The Gateway encrypts, not the Devices

All content and metadata are encrypted by the Gateway before anything reaches Telegram. Devices send plaintext to the Gateway over a private network. (Amended by [ADR-0006](./0006-cloudflare-tunnel-with-browser-wrapped-upload-keys.md): uploads now arrive encrypted under a browser-made key that the Gateway unwraps; the Gateway still holds the Master Key.) We chose this over true end-to-end encryption on each Device because Device-side crypto would have to be built three times (browser, iOS File Provider, Mac) and would push thumbnails, previews and search onto every Device.

The Master Key is 256 random bits whose only lasting form is the Owner's 24-word Recovery Phrase. (Superseded in part by [ADR-0016](./0016-two-independent-roots-one-per-cipher-layer.md): a drive now has two Master Keys, A and B, and two Recovery Phrases; everything below holds for each.) It is never stored in Telegram, the Mirror or on the Gateway's disk, not even wrapped by a passphrase, because a wrapped copy kept anywhere permanent can be attacked by guessing passphrases offline forever. Without a stored copy, an attacker holding everything in Telegram faces a 256-bit random key (128-bit even against a quantum computer).

The Gateway runs on a rented cloud VM (Oracle Cloud), not hardware the Owner controls, so it keeps nothing readable at rest: the Master Key exists only in memory after the Owner Unlocks the Gateway with the Recovery Phrase, and Staged files and the read cache are encrypted on arrival. What remains trusted is the cloud provider not reading a running VM's memory, which we accept.

## Consequences

- The path between Devices and the Gateway must never be decrypted by a third party (see [ADR-0003](./0003-tailscale-not-cloudflare-for-device-access.md)).
- After every Gateway restart the drive is Locked until the Owner enters the Recovery Phrase; Devices cannot read or save in the meantime.
- Losing the Recovery Phrase loses the drive permanently. Rebuilding needs Telegram *and* the Recovery Phrase; neither is enough alone.

## Notes (#418)

- **The Recovery Phrase is standard BIP-39.** Its 24 words come from the official BIP-39 English wordlist, unmodified (SHA-256 `2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda`). Each word is 11 bits, 264 in all: the 256-bit key plus an 8-bit checksum, the first byte of the key's SHA-256, so a typo is caught.
- **The key check's plaintext is public on purpose.** It is the fixed text `keepsafe key check`: opening it proves the key, and the text itself is no secret.
- **A Staged Version survives a crash.** Saving reports success once a Version is Staged, so each file a Chunk is sealed into reaches the disk before it closes, and the Staging Manifest is saved before the copy in memory changes. Files an upload never committed, or a failed delete left behind, are removed at the next Unlock, when Staging opens.
