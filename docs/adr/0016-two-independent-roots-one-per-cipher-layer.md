# Two independent roots, one per cipher layer

[ADR-0004](./0004-symmetric-only-double-layer-format.md) seals every segment twice, with AES-256-GCM and then XChaCha20-Poly1305, so that a break of either cipher alone exposes nothing. But both layer keys were derived with HKDF from one Master Key, and the Data Key wraps, key check and Passkey Unlock record used AES-256-GCM alone. A break of AES-256-GCM (or of HKDF) that reveals a wrap key or the Master Key would have opened both layers anyway. Now a drive has **two Master Keys**: A roots every AES-256-GCM layer, B every XChaCha20-Poly1305 layer, and nothing sealed under one cipher holds a key from the other root.

## Rules

- **Two Recovery Phrases.** `keepsafe init` makes Master Keys A and B, each 256 random bits, and prints them as Recovery Phrase A and Recovery Phrase B (24 BIP-39 words each). Unlock needs both; the web form has a field for each and says which one is wrong.
- **`seal` format 2.** A sealed object's header says format 2, and its caller gives one key per layer: an AES key derived from A and an XChaCha key derived from B. Each object's two layer keys are derived from those with the object's salt, under `keepsafe/v2/layer/aes-256-gcm` and `keepsafe/v2/layer/xchacha20-poly1305`. The header layout, segments, nonces and associated data are as in ADR-0004.
- **Every purpose gets one key from each root.** The Journal, Compartment, backend and staging keys of ADR-0004 and later ADRs become pairs: HKDF(A, `keepsafe/v2/<purpose>/aes`) and HKDF(B, `keepsafe/v2/<purpose>/xchacha`).
- **Two Data Keys per Version**, both random: one for the AES layer, one for the XChaCha layer. The Journal record stores them as one 133-byte blob, `[2][AES-256-GCM wrap under A][XChaCha20-Poly1305 wrap under B]`, each wrap a random nonce then the sealed key, bound to the Version's ID.
- **Single-cipher key checks.** `key-check-a` is sealed with AES-256-GCM only under a key from A, `key-check-b` with XChaCha20-Poly1305 only under a key from B, so Unlock checks each phrase without the other.
- **File Passwords** (`internal/protect` format 3): the password-derived key is split with HKDF into an AES key and an XChaCha key, and the file's inner layer is sealed with `seal` format 2. A password is still one root; the split only keeps the format the same.
- **Passkey Unlock** records are v3 and hold both phrases ([ADR-0013](./0013-passkey-unlock-seals-the-recovery-phrase-under-a-prf-secret.md)).
- **What stays on A.** The dedup key and the two Store names keep their v1 derivation from A, so existing hashes and channels still match. The transport key pair also stays on A for now; #247 replaces it with two random pairs.
- **Old drives keep working.** A drive made before this has one Master Key, which becomes A. Until it is migrated (#257) it has no B, keeps writing format 1, Unlocks with one phrase, and Locked `/status` says `"phrases": 1`. Format 1 objects keep opening on a migrated drive, under keys derived from A as before. The epoch stays 1, because the Master Key A is unchanged.

## What this does not protect against

- **A break of both ciphers**, or the Owner losing either phrase. Either phrase alone opens nothing, so losing one loses the drive.
- **Format 1 objects**, until the migration re-seals them. They still depend on A alone.
- **The transport handoffs** (Session Secret, Recovery Phrase) under one HPKE exchange each, until #247.
- **The Passkey Unlock record**, still sealed with AES-256-GCM alone, until #248.

## Considered Options

- **One Master Key with two HKDF branches**: no second phrase, but an HKDF break or a leaked Master Key opens both layers.
- **One 48-word phrase**: the same two keys, but a single field to get wrong, and no way to say which half is wrong.
- **Wrapping the Data Keys with the two-key `seal`**: one wrap instead of two, but a wrap under both ciphers links the roots again.

## Consequences

- The Owner keeps two pieces of paper (or one with both phrases) instead of one. Back them up the same way.
- `keepsafe init` and `keepsafe unlock` ask for and print two phrases. A one-phrase drive still Unlocks with one, and two phrases for it are refused.
- A Version's wrapped Data Keys take 133 bytes in its Journal record instead of 86.
- Independent Python implementations of both `seal` formats are checked in CI against frozen digests.
