# Keys and secrets

Every key and secret Keepsafe creates or holds, where it lives, and what happens if it leaks or is lost. "Status" says whether the code exists yet.

## The key hierarchy (stored data)

```
Recovery Phrase (24 words) ──► Master Key (256 bit)
  ├─► Journal key      ──► seals Journal records and Snapshots
  ├─► wrap key         ──► seals each Version's Data Key
  ├─► backend keys     ──► seal each Storage Backend's credentials on disk
  ├─► key-check key    ──► seals a known constant so Unlock can reject a wrong phrase
  ├─► transport key pair ──► receives browsers' wrapped Session Secrets
  ├─► staging key      ──► seals the Staging Manifest on the Gateway's disk
  └─► dedup key        ──► keys the hash of each Version's plaintext
Data Key (random, one per Version) ──► seals that Version's Chunks, Staged or Stored
Unlock Key (random, not derived) ──► receives the browser's wrapped Recovery Phrase
Passkey PRF secret (in the passkey) ──► seals the Recovery Phrase for Passkey Unlock
```

Each sealed object also gets two fresh layer keys (AES-256-GCM and XChaCha20-Poly1305), derived from its parent key plus a random 16-byte salt in the object header (ADR-0004). Those are never stored.

| Key | Made from | Lives | Protects | If lost | If leaked | Status |
|---|---|---|---|---|---|---|
| Recovery Phrase / Master Key | 256 random bits, encoded as 24 BIP-39 words with a checksum | **Only on paper / in the Owner's head**, plus, with Passkey Unlock on, sealed under one passkey's PRF secret in the Gateway's data directory (ADR-0013). In Gateway memory while Unlocked. Never on disk in the clear, in Telegram or in the Mirror. | Everything | The drive is gone for good | Whoever holds it plus the Telegram data can read the whole drive | M1 done |
| Journal key | HKDF(Master Key, `keepsafe/v1/journal`) | Memory only | Journal, Snapshots | Re-derivable from the phrase | Journal and Snapshots readable | M1 done |
| Wrap key | HKDF(Master Key, `keepsafe/v1/data-key-wrap`) | Memory only | Wrapped Data Keys | Re-derivable | Every Data Key can be unwrapped, so all content is readable | M1 done |
| Data Key | 256 random bits per Version | Wrapped, inside that Version's Journal record | One Version's Chunks | Re-derivable by unwrapping | One Version readable | M1 done |
| Store names | First 64 bits of HKDF(Master Key, `keepsafe/v1/store-name/content` or `/journal`), in hex | The Storage Backend, as the two Stores' names (in Telegram, channel titles) | Lets a Gateway on an empty disk find the Stores (ADR-0007, ADR-0009) | Re-derivable | Only that two Stores belong together; nothing about their content | M4 done |
| Backend key | HKDF(Master Key, `keepsafe/v1/backend/<name>`), one per Storage Backend by its config name | Memory only | That backend's credentials on the Gateway's disk (Telegram: its session file) (ADR-0005, ADR-0009) | Re-derivable | That backend's credentials can be stolen from the disk file | M4 done |
| Key-check key | HKDF(Master Key, `keepsafe/v1/key-check`) | Memory only | A tiny known-constant file used to verify the phrase at Unlock | Re-derivable | Nothing of value (the constant is public) | M2 |
| Transport key pair | HPKE `DeriveKeyPair` on HKDF(Master Key, `keepsafe/v1/transport-kem`), KEM `MLKEM768X25519` | Private half: rebuilt for each session from a seed derived once per Unlock and kept in guarded memory, wiped at Lock (#204). Public half: served at `GET /transport-key` while Unlocked; its fingerprint (first 128 bits of SHA-256) is printed by `init` and `keepsafe fingerprint`, and pinned by the browser. | Wrapped Session Secrets (ADR-0006) | Re-derivable | Session Secrets recorded in transit can be unwrapped | M2b |
| Session Secret | 256 random bits per browser session, made in the browser | Browser memory; the Gateway holds it in a slot of one shared pinned page until the session ends or it Locks | All uploads and downloads of that session, in transit. Wrapped with HPKE (`HKDFSHA256`, `AES256GCM`, the Owner's Access identity in `info`); per-object keys are HKDF(Session Secret, `keepsafe/v1/transport/upload` or `/download` + object id) | The session restarts | That session's recorded traffic is readable | Wrap and key derivation M2b; sessions M4 done |
| Staging key | HKDF(Master Key, `keepsafe/v1/staging`) | Memory only | The Staging Manifest: each Staged Version's wrapped Data Key, parent, name and starting Version. Staged content itself is sealed under its own Data Key as it arrives, so plaintext never reaches disk. | Re-derivable; Staged Versions resume Storing after the next Unlock | Names and layout of Staged files readable from the disk | M4 |
| Dedup key | HKDF(Master Key, `keepsafe/v1/dedup`) | Memory only | Keys an HMAC-SHA256 of each Version's whole plaintext, kept only inside sealed Journal Records, so an identical save shares Chunks instead of uploading again | Re-derivable | Nothing: the hashes stay sealed; without the key they can't be used to test guesses of content | M4 |
| File Password key | scrypt(Argon2id(File Password, salt), salt) with the file's 16-byte salt: Argon2id 19 MiB, 2 passes, 1 lane, then scrypt N=2^14, r=8, p=1; costs and salt in the file's `KSFP` format 2 header (`internal/protect`). Format 1 files, still opened, use Argon2id alone. | Browser memory only, for the session; never sent, never in browser storage | One password-protected file's inner layer, under the Gateway's own sealing | That file is unreadable for good, even with the Recovery Phrase | That file readable by whoever also holds its ciphertext | M4 (#67), scrypt #175 |
| Unlock Key pair | Random HPKE key pair, KEM `MLKEM768X25519`, made by `keepsafe init`. **Not derived from the Master Key.** | Private half: the Gateway's data directory, unsealed (a Locked Gateway must use it). Public half: served while Locked at `GET /unlock-key`; its fingerprint is printed by `init` and pinned by the browser. | The Recovery Phrase on its way to `POST /unlock` (ADR-0008) | Make a new one with `keepsafe unlock-key rotate`; every browser re-pins | Alone, nothing. Together with a recording of an Unlock request, the Master Key. | M4 done |
| Passkey Unlock record | The browser: HKDF-SHA256 of the passkey's PRF secret (for a random 32-byte salt), info `keepsafe/v1/passkey-unlock`, keys AES-256-GCM over the Recovery Phrase. Associated data (record `v: 2`, #206): label `keepsafe/v2/passkey-unlock-bound`, then the credential ID, the Owner's Access email and SHA-256 of the Unlock Key, each length-prefixed; an older record without `v` has the credential ID only, and is re-sealed as v2 after its next passkey Unlock | `data_dir/unlock-passkey` (0600 JSON: credential ID, salt, sealed phrase). Served to the Owner while Locked at `GET /unlock-passkey`. The PRF secret never leaves the passkey and the browser. | The Recovery Phrase, so a passkey tap Unlocks (ADR-0013) | Unlock with the typed phrase; set up a passkey again in More | The record alone, nothing. With the passkey, the Master Key: a synced passkey is only as safe as the provider it syncs in (iCloud Keychain, Google Password Manager, Bitwarden), so whoever controls that account **and** the Owner's Access email can Unlock. | #171 |

Rotating the Master Key (a Rekey) is not in v1. The header's Master Key epoch is the hook for it.

## Other secrets (not part of the stored format)

| Secret | Purpose | Where it lives | Notes | Status |
|---|---|---|---|---|
| Cloudflare Tunnel token | Lets `cloudflared` connect the Gateway to Cloudflare | Environment variable for the `cloudflared` container | Replaces the Tailscale auth key and tsnet node key (ADR-0006) | Planned |
| Cloudflare Access team domain and audience | The Gateway uses them to verify Access tokens | Config file | Not secrets. The signing keys are public and fetched from the team domain. | M2b |
| CSRF token | Protects state-changing requests that the identity provider authenticates with a cookie | Computed per request: HMAC of the Login's email and expiry under a random per-process secret | Not an encryption key. Lost on restart; the browser fetches a new one. | M2b |
| Telegram `api_id` / `api_hash` | Identifies the app to Telegram | Environment variables | Per-app, not per-user. Not secret from Telegram. | M2 |
| Telegram session | Keeps the Storage Account logged in | Data directory, sealed under the `telegram` backend key | Created by `keepsafe login`. Unreadable while Locked. | M2 |
| Storage Account phone, login code, 2FA password | One-time login | Typed at the prompt, never stored | | M2 |
| Cloudflare R2 access key | Reading and writing the Mirror | Data directory, sealed under the `r2` backend key; entered in `keepsafe login` (ADR-0011) | Scope it to the one bucket. Unreadable while Locked. | M5 |
| WARP / SOCKS5 proxy address | Telegram traffic path | Config file | Not a secret | M2 / M7 |

## What to back up

- **The 24 words.** Paper, in more than one physical place. There is no other way in and no reset.
- Nothing else is needed to rebuild the drive. Everything else (Index, session, staged files) can be recreated or is disposable. The Storage Account is only needed to read the data, so keep its login details somewhere safe too.

## Threat notes

- A stolen Gateway disk reveals no content, no Master Key and no usable Telegram session. Combined with a recording of an Unlock passing through Cloudflare, it reveals the Master Key (ADR-0008).
- The read cache holds Chunks exactly as they come from Telegram, still sealed under their Data Keys, so it needs no key of its own. It survives restarts, and after each Unlock it deletes any cached Chunk no Version refers to, so Purged content does not linger on disk. If swap is on, it may reveal filenames from the in-memory Index (see "Memory hardening limits" in `docs/setup.md`).
- A stolen Telegram or Mirror copy reveals only ciphertext, and not even file sizes at a useful grain (Chunks have random names).
- The Gateway runs on a rented VM, so the cloud provider could read a running VM's memory. That trust is accepted in ADR-0002. See "Memory hardening limits" in `docs/setup.md` (to be written in M2).
