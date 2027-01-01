# Stored data uses symmetric, two-layer encryption only

Everything stored in Telegram and the Mirror is encrypted with 256-bit symmetric keys only, with no public-key encryption anywhere in the stored format. Data lives there indefinitely, and quantum computers break public-key schemes (RSA, X25519, age recipients) but only halve the strength of 256-bit symmetric keys. Each 64 KiB segment is encrypted twice, with AES-256-GCM and then XChaCha20-Poly1305 under independent keys, so a future break of either algorithm alone exposes nothing. That costs a few percent of one CPU core at Telegram's upload speeds.

(Superseded in part by [ADR-0016](./0016-two-independent-roots-one-per-cipher-layer.md): the two layers' keys now come from two independent Master Keys, and each Version has two Data Keys, one per layer. Objects written before keep this format, `seal` format 1.)

(See also [ADR-0014](./0014-secure-compartments-add-a-keccak-layer-under-a-third-root.md): secure Compartments add a third, Keccak layer, cipher suite 2.)

## Format rules

- Every saved Version gets a fresh random Data Key, wrapped by the Master Key and stored in its Journal record. A Data Key never encrypts more than one Version, and segment numbers are the nonces, so no key ever sees the same nonce twice.
- Each segment's associated data binds it to its Version, Chunk number, segment number and whether it is the final segment, so swapped, reordered or truncated content fails to decrypt.
- A small plaintext header on every Chunk, Journal record and Snapshot names the format version, Master Key epoch and cipher suite, so algorithms or keys can change later (a Rekey) without guessing how old data was written.
- Chunks are uploaded under random names, and only Go's standard and `x/crypto` implementations are used. We design the format; we never implement a cipher.

## Considered Options

- **Single layer of XChaCha20-Poly1305**: already sufficient by most experts' standards; rejected only because the data is meant to last "forever".
- **age or other public-key envelopes**: convenient tooling, but X25519 recipients are exactly what a future quantum computer breaks.

## Notes (#418)

- **Segment lengths.** Every segment is full except the last, which holds 1 to 64 KiB of plaintext. An empty last segment exists only in an empty object, which is that one segment. A sealed length no writer could produce is refused as malformed.
- **An empty object is still checked.** Opening one decrypts its single empty segment, so a wrong key, Context or tag fails even though there is no plaintext to read.
