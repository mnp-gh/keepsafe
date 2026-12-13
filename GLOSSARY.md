# Keepsafe

A personal, iCloud-Drive-like file drive whose encrypted bytes live in a Storage Backend (Telegram in v1), fronted by a single service in the owner's home lab.

## Language

### People and places

**Owner**:
The one person whose drive this is. In v1 the Owner is the only user.
_Avoid_: User, account, admin

**Device**:
Any machine the Owner uses to reach the drive: iPhone, Mac, or a browser on Android or elsewhere.
_Avoid_: Client, frontend

**Gateway**:
The single home-lab service that holds the Storage Backend's credentials and that every Device talks to. Devices never talk to the Storage Backend directly.
_Avoid_: Server, backend, relay

### Storage

**Storage Backend**:
The service where Chunks, the Journal and Snapshots are kept. Telegram in v1; meant to be swappable later.
_Avoid_: Engine, provider, cloud

**Locked / Unlocked**:
The Gateway's two states. After any restart it is Locked, holding no key and serving nothing, until the Owner Unlocks it with the Recovery Phrase.
_Avoid_: Sealed, offline, logged out

**Recovery Phrase**:
The 24 words that are the drive's Master Key, held only by the Owner. Nothing stored in Telegram, the Mirror or on the Gateway's disk can be decrypted without it.
_Avoid_: Passphrase, password, seed, secret

**Master Key**:
The single random key from which all of the drive's encryption ultimately derives. Its only lasting form is the Recovery Phrase.
_Avoid_: Root key, main key, drive key

**Data Key**:
The random key that encrypts one Version's Chunks and nothing else. It is stored only in wrapped form, in that Version's Journal record.
_Avoid_: File key, content key

**Session Secret**:
The random key a Device makes at the start of a session and wraps to the Gateway's public key. Both sides derive the keys that encrypt uploads and downloads from it, so Cloudflare sees only ciphertext. It is held in memory only and ends with the session or when the Gateway Locks.
_Avoid_: Session key, transfer key, Upload Key

**Storage Account**:
The dedicated Telegram account the drive is stored in. It is never the Owner's personal Telegram account.
_Avoid_: Telegram user, bot

**Index**:
The Gateway's local, disposable record of what is stored where. It can always be rebuilt from Telegram alone.
_Avoid_: Database, catalog, metadata store

**Chunk**:
An encrypted, fixed-maximum-size piece of a file's content, stored as one Telegram message. Telegram only ever holds Chunks, never plaintext.
_Avoid_: Part, block, slice, shard

**Journal**:
The append-only, encrypted record of every change to the drive (create, new Version, rename, move, delete, purge), stored in Telegram. Replaying it rebuilds the Index.
_Avoid_: Log, history, changelog, event stream

**Snapshot**:
An encrypted copy of the whole Index at one point in the Journal, stored in Telegram so a rebuild doesn't have to replay the Journal from the beginning.
_Avoid_: Checkpoint, backup, dump

**Mirror**:
A second, independent copy of selected encrypted Chunks, Journal and Snapshots in a cloud bucket, kept so the drive survives a Storage Account ban.
_Avoid_: Backup, replica, second copy

**Mirrored Folder**:
A folder the Owner has marked so that it, and everything beneath it, is also kept in the Mirror. All other content lives only in Telegram.
_Avoid_: Important folder, protected folder, pinned folder

### File lifecycle

**Staged**:
A Version the Gateway has accepted and saved locally but not yet written to Telegram. Saving reports success to the Device at this point.
_Avoid_: Pending, uploading, queued

**Stored**:
A Version whose Chunks and Journal record are in Telegram. Only Stored content can be dropped from the Gateway's local disk.
_Avoid_: Synced, uploaded, committed

**Version**:
One saved state of a file's content. Overwriting a file creates a new Version; earlier Versions are kept for 30 days.
_Avoid_: Revision, snapshot

**Trash**:
Where deleted files and folders wait for 30 days before they are permanently purged.
_Avoid_: Recycle bin, deleted items

**Conflict Copy**:
A sibling file created when two Devices save the same file from the same starting Version. Neither edit is lost.
_Avoid_: Duplicate, fork, merge
