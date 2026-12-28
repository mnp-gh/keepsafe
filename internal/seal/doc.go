// Package seal implements Keepsafe's on-storage encryption format (ADR-0004).
//
// Everything Keepsafe stores (Chunks, Journal records, Snapshots, wrapped Data
// Keys) is a "sealed object" laid out like this:
//
//	┌──────────────────────────── header (22 bytes, readable) ───────────────────────────┐
//	│ format version (1) │ cipher suite (1) │ Master Key epoch (4) │ random salt (16)     │
//	└─────────────────────────────────────────────────────────────────────────────────────┘
//	┌ segment 0: up to 64 KiB of plaintext, encrypted twice, + 32 bytes of tags ┐
//	┌ segment 1 ...                                                             ┐
//	┌ last segment: marked "final" so a missing tail is detected                ┐
//
// Each segment is encrypted with AES-256-GCM and then XChaCha20-Poly1305. The
// two layer keys are derived from the caller's keys and the object's random
// salt, so every object gets its own fresh pair of keys. That is what makes it
// safe to use the segment number as the nonce. Format 2 takes one caller key
// per layer, from independent roots; format 1 derived both layer keys from a
// single caller key and is still read (see Keys).
//
// Cipher suite 2, for secure Compartments (#250), adds a third layer from a
// third family, the Keccak sponge, under its own 512-bit key: inside to
// outside, Keccak, XChaCha20-Poly1305, AES-256-GCM. The Keccak layer XORs a
// cSHAKE256 keystream and appends an HMAC-SHA3-512 tag, so a segment carries
// 96 bytes of tags instead of 32 (see Overhead).
//
// Every segment is also bound (as authenticated "associated data") to the
// header, to whether it is the final segment, and to a caller-supplied Context
// naming what the object is. As a result an object refuses to open if any
// byte changed, if segments were reordered, duplicated or dropped, or if it is
// presented as a different object than the one it was sealed as.
//
// Use Seal and OpenBytes for small objects, NewWriter to seal a stream,
// NewReader to open one, and Open to read any byte range of a large object without decrypting all of it.
package seal
