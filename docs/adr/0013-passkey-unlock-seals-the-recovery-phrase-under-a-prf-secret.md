# Passkey Unlock seals the Recovery Phrase under a passkey's PRF secret

Every restart Locks the Gateway, and an image update restarts it, so the Owner typed 24 words several times a day. **Passkey Unlock** turns that into one passkey tap. The Unlock itself doesn't change: the browser still wraps the Recovery Phrase to the pinned Unlock Key and sends `POST /unlock` ([ADR-0008](./0008-unlock-through-cloudflare-with-an-unlock-key.md)). What changes is where the browser gets the phrase.

## Rules

- **Setup:** the browser makes a passkey (discoverable, user verification required) with the WebAuthn PRF extension. It asks for the PRF secret for a random 32-byte salt. HKDF-SHA256 (no salt, info `keepsafe/v1/passkey-unlock`) turns that secret into an AES-256-GCM key, which seals the phrase under a random 12-byte nonce with the credential ID as associated data.
- **Kept on the Gateway:** the browser sends `{credential, salt, sealed}` with the phrase, through the session's sealed channel, as `PUT /unlock-passkey`. The Gateway checks that the phrase opens this drive (the key check) and stores only the record, 0600, at `data_dir/unlock-passkey`. A phrase that doesn't open the drive gets a 422, and nothing is saved.
- **Unlock:** a Locked Gateway serves the record to the Owner at `GET /unlock-passkey`. The browser asks the passkey for the PRF secret for that salt, opens the phrase, and Unlocks as if it had been typed. The typed phrase always still works.
- **One passkey.** Setting up again replaces the record, after a confirm. `DELETE /unlock-passkey` removes it. Changing it needs an Unlocked Owner session; reading it does not.
- **No PRF, no passkey:** if the passkey's provider gives no PRF secret (Firefox today, or a manager that doesn't pass it through), setup refuses and saves nothing.
- **Nothing checks the WebAuthn signature.** The challenge is random and thrown away. Only the passkey's PRF secret opens the record, and a signature would add nothing to that.

## What this does not protect against

- **The passkey plus the record.** Whoever can use the passkey (for example by holding the Bitwarden account it syncs in) and can fetch the record (by passing the Owner's Access login, or by reading the Gateway's disk) gets the Master Key. Before this, the Recovery Phrase existed only on paper.
- **The cases ADR-0008 already lists** (the disk plus a recorded Unlock, and a tampering Cloudflare). They are unchanged.

## Post-quantum

The record is sealed only with symmetric primitives: HMAC-SHA-256 inside the authenticator, then HKDF-SHA256 and AES-256-GCM. A quantum computer at most halves their strength, leaving about 128 bits. The phrase still reaches the Gateway through the hybrid ML-KEM Unlock Key. One exception: a USB or NFC security key protects the PRF secret on its way to the browser with classical ECDH. Platform passkeys and password-manager passkeys don't use that channel.

## Considered Options

- **The Master Key sealed on the Gateway's disk, Unlocking itself after a restart:** no tap at all, but whoever copies the disk reads the drive. That undoes the point of a Locked Gateway ([ADR-0005](./0005-telegram-session-sealed-under-master-key.md)).
- **The record in each browser (localStorage) instead of on the Gateway:** nothing new on the Gateway, but every device sets up its own, and clearing site data drops it.
- **Letting the password manager autofill the phrase field:** no code, but still one fill per restart, and the phrase sits in the manager in the clear.
- **The record sealed again under the Unlock Key:** a Locked Gateway must open it to serve it, so it adds nothing against a disk thief.
- **Several passkeys:** would let a Bitwarden passkey and a phone passkey coexist. One is simpler to reason about and to remove.

## Consequences

- `docs/keys.md` no longer says the Recovery Phrase exists only on paper.
- A passkey's relying party is the Gateway's hostname, so a passkey made on one hostname doesn't work on another. An IP address can't be a relying party.
- Removing the passkey from Bitwarden without removing it in More leaves a record nobody can open. Unlocking falls back to typing, and More can replace it.

## Update (#206, 2026-12-17)

- **Binding:** a record now has `v: 2`. Its sealed phrase is bound to the credential ID, the Owner's Access email and SHA-256 of the drive's Unlock Key, so it opens only for that identity on that drive. Older records are bound to their credential ID only. They still open, and the browser re-seals them as v2 after the next passkey Unlock. The Gateway accepts only v2 records on `PUT /unlock-passkey`.
- **Stable user ID:** the passkey's `user.id` is the first 16 bytes of SHA-256(email, 0, SHA-256(Unlock Key)). Replacing the passkey in More overwrites the old one on the device instead of leaving an orphan. A drive that is initialised again gets a separate passkey.
- **Synced passkeys:** a synced passkey is only as safe as its provider. Whoever controls the Owner's iCloud Keychain, Google Password Manager or Bitwarden account **and** their Access email can Unlock the drive.

## Update (#246, 2026-12-19)

- **Two phrases:** on a drive with two Recovery Phrases ([ADR-0016](./0016-two-independent-roots-one-per-cipher-layer.md)) the record is `v: 3` and holds both, A then B, still sealed with AES-256-GCM alone until #248. The Gateway accepts only `v: 3` on such a drive and `v: 2` on one not yet migrated.

## Update (#248, 2026-12-19)

- **The user ID carries the secret, so Bitwarden works.** At setup the browser gives the passkey a random 32-byte `user.id`, which every passkey manager returns as `userHandle` at sign-in. If the manager also gives a PRF secret, the key is HKDF over both; otherwise over the user ID alone. Bitwarden gives no PRF secret today.
- **Record v4** says which, in `secret` (`prf` or `user-id`), and holds the Recovery Phrases sealed with seal format 2: HKDF splits the secret into an AES-256-GCM key and an XChaCha20-Poly1305 key (`keepsafe/v2/passkey-unlock/aes` and `/xchacha`), and the seal is bound to the credential, identity and drive. The Gateway accepts only v4, and older records no longer open: the Owner sets the passkey up again, and the typed phrases always work.
- **Trade-off.** `user.id` is stored data, not a secret by spec. For a synced passkey that changes nothing, since its manager also holds the PRF secret. For a hardware key or a phone's secure chip without PRF, it is weaker than a PRF secret, which never leaves the chip. Script on the origin gets it, as it would a PRF result.
- **Replacing** taps the old passkey once for its user ID and gives the new passkey the same one, so a manager that keeps one passkey per site and user ID overwrites it (#206's aim). "Start fresh with a new secret", for a suspected leak, makes a new one, and the old passkey stays in the manager until the Owner deletes it there.
