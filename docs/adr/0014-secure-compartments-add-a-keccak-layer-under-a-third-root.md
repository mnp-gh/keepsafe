# Secure Compartments add a Keccak layer under a third root

[ADR-0004](./0004-symmetric-only-double-layer-format.md) seals every segment with AES-256-GCM and XChaCha20-Poly1305, and [ADR-0016](./0016-two-independent-roots-one-per-cipher-layer.md) gives each layer its own root. Both ciphers could still fall to one line of cryptanalysis general enough to reach a substitution-permutation network and an add-rotate-xor design. A Compartment the Owner marks **secure** therefore adds a third layer from a third family, the Keccak sponge (the SHA-3 permutation), under a third root, **Master Key C**. Reading a secure Compartment means breaking AES, ChaCha and Keccak, and having all three phrases. Its 512-bit keys also keep 256-bit security against a quantum computer.

## Rules

- **Cipher suite 2.** The `seal` header's suite byte (ADR-0004) says 2. Layers, inside to outside: Keccak, then XChaCha20-Poly1305, then AES-256-GCM. Segments keep 64 KiB of plaintext and gain 96 bytes, not 32. Only format 2 has suite 2. A suite-1 object never opens with a Keccak key, and a suite-2 object never opens without one.
- **The Keccak layer.** Built only from `crypto/sha3`, `crypto/hmac` and `crypto/hkdf`: we assemble the mode, encrypt-then-MAC, but write no primitive.
  - Two 512-bit keys per object, from HKDF-SHA3-512 of the caller's Keccak key and the object's salt: `keepsafe/v2/layer/keccak-stream` and `keepsafe/v2/layer/keccak-mac`.
  - The keystream is cSHAKE256, with customisation `keepsafe/v2/layer/keccak-stream`, absorbing the stream key then the segment number (8 bytes, big-endian). It is XORed with the plaintext.
  - The tag is HMAC-SHA3-512 over the segment number, the length of the associated data (8 bytes, big-endian), the associated data and the ciphertext. Its 64 bytes follow the segment.
  - The associated data is the same as the other layers'.
  - The nonce is the segment number, as before, since every object's keys are fresh from its salt.
- **Master Key C.** 512 random bits, shown as **Recovery Phrase C**: two standard 24-word BIP-39 phrases, C1 then C2, each with its own checksum, so a typo is reported in its half.
  - C roots every Keccak layer and nothing else. No AES or ChaCha key comes from C, and no Keccak key from A or B.
  - C's tree uses SHA-3 only, so a break of SHA-256 doesn't reach it either.
  - It is made with the drive's first secure Compartment, in the web app or by `obsignet key-c`. It is shown once, three random words are typed back as for phrase B, and the Gateway keeps only `key-check-c`, sealed by the Keccak layer alone.
- **Opening.** Phrases A and B Unlock the drive as before. Secure Compartments stay closed, listed to the Owner as a count with no names, until phrase C is typed. They close again on Close or at Lock.
  - C is held in guarded memory only while they are open.
  - C is never in a Passkey Unlock record: it is always typed.
  - Wrong guesses wait as at Unlock.
- **In transit.** The browser sends phrase C, and receives a new one, through two fresh export-only HPKE exchanges, one with each transport key pair, using the SHAKE256 KDF. The AES key comes from A's exchange, the XChaCha key from B's, and half of the Keccak key from each. It travels sealed in suite 2, inside the session's own sealing.
- **What a secure Compartment seals in suite 2.** Its name, Journal, Snapshots, Staging Manifest, content, and the File Password layer of files uploaded into it.
  - The File Password stays one root. Its Keccak key comes from the same password key by HKDF-SHA3-512 (`keepsafe/v2/file-password/keccak`), and the browser reads each file's suite from its header.
  - Data Keys are three per Version, wrapped as `[3][AES-256-GCM wrap under A][XChaCha20-Poly1305 wrap under B][Keccak wrap under C]`. Each wrap is single-cipher, by ADR-0016's rule.
  - Its header `h`, which says `secure`, stays under A and B, so the Gateway can find a Compartment and know it is secure without C.
- **Secure is for life.** A Compartment is marked secure when it is made and never changes. The re-seal of #266 skips it: it is born two-root.
  - A Copy between a secure Compartment and anywhere else decrypts each file and seals it again for where it lands, in the background. Other copies still reuse the Stored Chunks.
  - A protected file's File Password layer is copied as it is.
- **Secure traffic is suite 2 too (#310).** Every request and response about a secure Compartment is sealed with a secure transport secret: its Entries, Uploads and downloads, Copies to or from it, making, sharing or shredding it, and a Compartments list that names it. Each session, the Owner's or a Guest's, gets its own while the secure Compartments are open, from two fresh export-only HPKE exchanges with the SHAKE256 KDF (`POST /secure/keys`): AES from A's, XChaCha from B's, half of the Keccak key from each. Nothing in it comes from the Session Secret. Close and Lock wipe them all, and a request sealed the ordinary way gets 428 and no secure content.
- **Everything else is unchanged.** Ordinary drive data and Compartments stay suite 1, for speed, and so does their transport, whose keys rest on SHA-3 since #309.

## What this does not protect against

- **Losing phrase C.** Every secure Compartment is gone for good. Losing A or B still loses the whole drive.
- **A Gateway that is compromised while secure Compartments are open.** C is in its memory then, as A and B are while Unlocked (ADR-0002).
- **Size and timing.** Like any Compartment, the Storage Backend sees how much a secure one holds and when it changes.
- **The File Password layer of a protected file copied into a secure Compartment.** It stays in the suite it was made in. The Gateway's own sealing around it is suite 2.

## Considered Options

- **Ascon-AEAD128.** A sponge too, but with a 128-bit key (about 64-bit against a quantum computer), and not in Go's std or `x/crypto`.
- **Twofish.** It borrows AES's S-box and MDS design and ARX additions, so it isn't independent of either. The `x/crypto` package is deprecated.
- **AES-GCM-SIV and other SIV modes.** Still AES.
- **Threefish-512/1024.** Native 512-bit keys, but pure ARX like ChaCha, and no Go implementation.
- **Kalyna, SHACAL-2.** Kalyna is an AES-like SPN, and SHACAL-2 is SHA-256's compression function.
- **One 48-word phrase for C.** The same key, but no way to say which half has the typo.
- **Suite 2 for the whole drive.** About 4× slower per byte (≈250 MB/s on an M3 against ≈1,000), for data the Owner hasn't asked to protect further.

## Consequences

- A drive with secure Compartments has 96 words in all: 24 each for A and B, and 48 for C.
- Secure content costs about 4× the CPU per byte, still far above Telegram's upload rates, and 0.15% more space. Its Chunks hold slightly less plaintext, so they still fit the Chunk limit.
- `internal/seal/testdata/format_v2.py` implements suite 2 with pycryptodome's cSHAKE256 and Python's own HMAC-SHA3-512 and HKDF. CI checks it against a frozen digest.
