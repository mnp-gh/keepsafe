# Two independent roots, one per cipher layer

[ADR-0004](./0004-symmetric-only-double-layer-format.md) seals every segment twice, with AES-256-GCM and then XChaCha20-Poly1305, so that a break of either cipher alone exposes nothing. But both layer keys were derived with HKDF from one Master Key, and the Data Key wraps, key check and Passkey Unlock record used AES-256-GCM alone. A break of AES-256-GCM (or of HKDF) that reveals a wrap key or the Master Key would have opened both layers anyway. Now a drive has **two Master Keys**: A roots every AES-256-GCM layer, B every XChaCha20-Poly1305 layer, and nothing sealed under one cipher holds a key from the other root.

(See also [ADR-0014](./0014-secure-compartments-add-a-keccak-layer-under-a-third-root.md): secure Compartments add a third root, Master Key C, for a third, Keccak layer.)

## Rules

- **Two Recovery Phrases.** `obsignet init` makes Master Keys A and B, each 256 random bits, and prints them as Recovery Phrase A and Recovery Phrase B (24 BIP-39 words each). Unlock needs both; the web form has a field for each and says which one is wrong.
- **`seal` format 2.** A sealed object's header says format 2, and its caller gives one key per layer: an AES key derived from A and an XChaCha key derived from B. Each object's two layer keys are derived from those with the object's salt, under `keepsafe/v2/layer/aes-256-gcm` and `keepsafe/v2/layer/xchacha20-poly1305`. The header layout, segments, nonces and associated data are as in ADR-0004.
- **Every purpose gets one key from each root.** The Journal, Compartment, backend and staging keys of ADR-0004 and later ADRs become pairs: HKDF(A, `keepsafe/v2/<purpose>/aes`) and HKDF(B, `keepsafe/v2/<purpose>/xchacha`).
- **Two Data Keys per Version**, both random: one for the AES layer, one for the XChaCha layer. The Journal record stores them as one 133-byte blob, `[2][AES-256-GCM wrap under A][XChaCha20-Poly1305 wrap under B]`, each wrap a random nonce then the sealed key, bound to the Version's ID.
- **Single-cipher key checks.** `key-check-a` is sealed with AES-256-GCM only under a key from A, `key-check-b` with XChaCha20-Poly1305 only under a key from B, so Unlock checks each phrase without the other.
- **File Passwords** (`internal/protect` format 3): the password-derived key is split with HKDF into an AES key and an XChaCha key, and the file's inner layer is sealed with `seal` format 2. A password is still one root; the split only keeps the format the same.
- **Passkey Unlock** records hold both phrases. Since #248 they are v4, sealed with `seal` format 2 under two keys split from the passkey's secret ([ADR-0013](./0013-passkey-unlock-seals-the-recovery-phrase-under-a-prf-secret.md)).
- **What stays on A.** The dedup key and the two Store names keep their v1 derivation from A, so existing hashes and channels still match. A drive not yet migrated also keeps its transport key pair derived from A. A two-root drive has two random transport key pairs and a second Unlock Key, one per root, and the browser's handoffs use both (#247, [ADR-0006](./0006-cloudflare-tunnel-with-browser-wrapped-upload-keys.md), [ADR-0008](./0008-unlock-through-cloudflare-with-an-unlock-key.md)).
- **Old drives keep working.** A drive made before this has one Master Key, which becomes A. Until it is migrated it has no B, keeps writing format 1, Unlocks with one phrase, and Locked `/status` says `"phrases": 1`. Format 1 objects keep opening on a migrated drive, under keys derived from A as before. The epoch stays 1, because the Master Key A is unchanged.

## Migration (#257)

- **Adding B.** While Unlocked, the Gateway makes Master Key B and shows phrase B once: in the web app's More, or with `obsignet migrate` on the host so B never passes through Cloudflare. The Owner types three random words of it back. Only then does the Gateway write `key-check-a` and `key-check-b` and reopen the drive under both roots, without ending any session. From then on Unlock needs both phrases and new writes are format 2. A Passkey Unlock record is sealed again to hold both phrases with one tap, or turned off.
- **First Unlock with both phrases.** The Gateway makes transport key pairs A and B and Unlock Key B, and every browser re-pins once (#247).
- **Re-seal in the background.** While Unlocked, the Gateway copies each Version still in format 1 into format 2 under fresh Data Keys, one at a time with a short pause, and records a `reseal` Change that every Version sharing its Chunks takes. Compartment headers and names are put again. The Telegram session, the R2 key and the Staging Manifest are sealed again when they are next read. What is left is worked out from the objects on each pass, with no progress file, so a Lock or restart resumes at the next Unlock. More shows it under Re-seal.
- **Old objects.** Old Chunks are left for the usual Cleanup. Once nothing is left, two forced Snapshots let ADR-0007 trimming delete the format 1 Journal Records and Snapshots; the hash chain isn't rewritten. The Mirror isn't re-sealed on its own: Reconcile copies the new objects across.

## What this does not protect against

- **A break of both ciphers**, or the Owner losing either phrase. Either phrase alone opens nothing, so losing one loses the drive.
- **Format 1 objects**, until the re-seal reaches them, and old Chunks until Cleanup deletes them. They depend on A alone.
- **Phrase B shown in the browser.** It reaches the browser over the session channel of a drive not yet migrated, which is rooted in A alone. This was accepted; `obsignet migrate` avoids it.
- **A drive not yet migrated** keeps every single-root path: one transport pair and one Unlock Key, both under A.

## Considered Options

- **One Master Key with two HKDF branches**: no second phrase, but an HKDF break or a leaked Master Key opens both layers.
- **One 48-word phrase**: the same two keys, but a single field to get wrong, and no way to say which half is wrong.
- **Wrapping the Data Keys with the two-key `seal`**: one wrap instead of two, but a wrap under both ciphers links the roots again.

## Consequences

- The Owner keeps two pieces of paper (or one with both phrases) instead of one. Back them up the same way.
- `obsignet init` and `obsignet unlock` ask for and print two phrases. A one-phrase drive still Unlocks with one, and two phrases for it are refused.
- A Version's wrapped Data Keys take 133 bytes in its Journal record instead of 86.
- Independent Python implementations of both `seal` formats are checked in CI against frozen digests.

## Notes (#418)

- **Unlock sends no confirmation.** A two-key Session Secret handoff seals a short confirmation so the Gateway knows both exchanges used its keys (#247). Wrapping the phrases to the two Unlock Keys needs none: the sealed phrases open only under the keys the exchanges made, so they confirm the exchange themselves.
