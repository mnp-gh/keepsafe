# Obsignet

A personal, iCloud-Drive-like file drive whose encrypted bytes live in a Storage Backend (Telegram in v1), fronted by a single service in the owner's home lab.

## Language

### People and places

**Owner**:
The one person whose drive this is, and the only one who Unlocks. Anyone else who signs in is a Guest.
_Avoid_: User, account, admin

**Device**:
Any machine the Owner uses to reach the drive: iPhone, Mac, or a browser on Android or elsewhere.
_Avoid_: Client, frontend

**Gateway**:
The single home-lab service that holds the Storage Backend's credentials and that every Device talks to. Devices never talk to the Storage Backend directly.
_Avoid_: Server, backend, relay

### Storage

**Storage Backend**:
The service where Chunks, the Journal and Snapshots are kept. Telegram in v1; another is a new adapter behind the same interface (ADR-0009).
_Avoid_: Engine, provider, cloud

**Locked / Unlocked**:
The Gateway's two states. After any restart it is Locked, holding no key and serving nothing, until the Owner Unlocks it with the Recovery Phrase.
_Avoid_: Sealed, offline, logged out

**Recovery Phrase**:
The 24 words that are one of the drive's Master Keys, held only by the Owner. A drive has two, Recovery Phrase A and Recovery Phrase B, and Unlocks with both; one made before #246 has only A until it is migrated. Nothing stored in the Storage Backend, the Mirror or on the Gateway's disk can be decrypted without them.
_Avoid_: Passphrase, password, seed, secret

**Recovery Phrase C**:
The 48 words, two halves C1 and C2 of 24 words each, that are Master Key C. Only a drive with a secure Compartment has one. Typed to open the secure Compartments, never kept in a passkey (ADR-0014).
_Avoid_: Third phrase, phrase 3, secure password

**Master Key**:
One of the drive's two independent random roots: Master Key A, from which every AES-256-GCM layer's keys derive, and Master Key B, from which every XChaCha20-Poly1305 layer's keys derive, so breaking one cipher reveals nothing sealed under the other (ADR-0016). Each one's only lasting form is its Recovery Phrase.
_Avoid_: Root key, main key, drive key

**Master Key C**:
The third root, 512 random bits, from which every Keccak layer's keys derive and nothing else, through SHA-3 only. It seals the secure Compartments (ADR-0014). Its only lasting form is Recovery Phrase C.
_Avoid_: Secure key, Compartment key

**Data Key**:
One of the two random keys that encrypt one Version's Chunks and nothing else, one per cipher layer. They are stored only in wrapped form, in that Version's Journal Record, each wrapped under its own Master Key.
_Avoid_: File key, content key

**Session Secret**:
The random key a Device makes at the start of a session and wraps to the Gateway's public key. Both sides derive the keys that encrypt uploads and downloads from it, so Cloudflare sees only ciphertext. It is held in memory only and ends with the session or when the Gateway Locks.
_Avoid_: Session key, transfer key, Upload Key

**Unlock Key**:
A key pair the Gateway keeps on its disk, not derived from the Master Key, so that a Locked Gateway can receive the Recovery Phrase from a browser without Cloudflare reading it. It protects only the Unlock.
_Avoid_: Transport key, boot key

**Passkey Unlock**:
Unlocking with one passkey tap instead of typing the Recovery Phrase. The browser opens the phrase from a record the Gateway keeps, sealed under the passkey's PRF secret, then Unlocks as if it had been typed (ADR-0013).
_Avoid_: Auto-unlock, biometric unlock, remember me

**Storage Account**:
The account in the Storage Backend that the drive is stored in: in v1, a dedicated Telegram account, never the Owner's personal one.
_Avoid_: Telegram user, bot

**Archive account**:
The one Storage Account of a drive, or none, that the Owner chooses in More to hold only archived copies, such as the Mirror when it is the Mirror's target. Ordinary placement puts nothing new on it, and moves off what it held (#546).
_Avoid_: Backup account, cold account

**Archive folder**:
A drive folder the Owner has marked Archive in its sheet, once there is an Archive account: its files, and those of its subfolders unless they choose otherwise, are kept as one copy on the Archive account. Archive wins over One copy in the same folder. Archived files are shown apart, never as less protected (#547).
_Avoid_: Cold folder, archived folder

**Cold tier**:
The drive's setting, off or 3, 6 or 12 months, once there is an Archive account: a file not downloaded or previewed for that long is cold, and all its Versions are kept as one copy on the Archive account, its thumbnails staying where they are. Opening a cold file reads it from there and moves it back. A folder marked Never cold keeps its files, and those of its subfolders, from going cold. Cold files are shown apart, never as less protected (#548).
_Avoid_: Cold storage, deep archive, hibernation

**Index**:
The Gateway's local, disposable record of what is stored where. It can always be rebuilt from the Storage Backend alone.
_Avoid_: Database, catalog, metadata store

**Chunk**:
An encrypted, fixed-maximum-size piece of a file's content, stored as one object in the Content Store. The Storage Backend only ever holds Chunks, never plaintext.
_Avoid_: Block, slice, shard

**Upload Part**:
One request's worth of an upload from a Device, sealed under the Session Secret and kept under Cloudflare's request size limit. Upload Parts have nothing to do with Chunk boundaries.
_Avoid_: Chunk, piece, fragment

**Journal**:
The encrypted, ordered sequence of Journal Records describing every Change to the drive, stored in the Journal Store. Replaying it from the latest Snapshot rebuilds the Index; records older than the Snapshot before that are trimmed, so the drive eventually forgets purged files.
_Avoid_: Log, history, changelog, event stream

**Journal Record**:
One sealed entry in the Journal, holding one or more Changes. Each Journal Record is bound to the one before it, so a missing, reordered or altered record is detected.
_Avoid_: Journal entry, event, message

**Change**:
One alteration to the drive (create, new Version, rename, move, delete, restore, expire, purge, mark or unmark a Mirrored Folder). Changes reach the Storage Backend grouped into Journal Records.
_Avoid_: Event, operation, mutation

**Store**:
A named set of objects in the Storage Backend. The drive has two, the Content Store and the Journal Store, and each Compartment has its own two.
_Avoid_: Channel, bucket, container

**Content Store**:
The Store in the Storage Backend that holds Chunks. In Telegram it is a private channel.
_Avoid_: Content Channel, data channel, bucket

**Journal Store**:
The Store that holds Journal Records and Snapshots. A rebuild reads only this Store.
_Avoid_: Journal Channel, metadata store, log channel

**Totals**:
A folder's sizes, in plaintext bytes with the Trash left out: its files' newest Versions, and every Version they keep. The drive and each Compartment have them too. Each Change carries the new Totals of the folders it altered (ADR-0012).
_Avoid_: Usage, quota, folder size

**Snapshot**:
An encrypted copy of the whole Index at one point in the Journal, stored in the Journal Store so a rebuild doesn't have to replay the Journal from the beginning.
_Avoid_: Checkpoint, backup, dump

**Mirror**:
A second, independent copy of selected encrypted Chunks, Journal and Snapshots in a cloud bucket, kept so the drive survives a Storage Account ban.
_Avoid_: Backup, replica, second copy

**Mirrored Folder**:
A folder the Owner has marked so that it, and everything beneath it, is also kept in the Mirror. All other content lives only in the Storage Backend.
_Avoid_: Important folder, protected folder, pinned folder

### Sharing

**Guest**:
A person the Owner lets into a Compartment, recognised by the email they sign in to Cloudflare Access with. A Guest never Unlocks and never sees anything outside that Compartment. Inside it, a Guest sees everything, adds, and renames, moves, replaces, moves to Trash or restores only what they added. A file counts as added by whoever saved its newest Version, and a folder by whoever made it.
_Avoid_: User, member, collaborator, subscriber

**Compartment**:
A top-level part of the drive with its own Content Store and Journal Store, so it can be destroyed without touching the rest. The rest of the drive never mentions it. A Compartment with a Guest is how the Owner shares. Its name is sealed under the Master Key, and its Stores have a random title (ADR-0015).
_Avoid_: Shared channel, shared album, shared folder, vault

**Secure Compartment**:
A Compartment marked secure when it is made, for life: everything in it is sealed under Master Key C too, in a third, Keccak layer (cipher suite 2). After each Unlock it stays closed, listed to the Owner as a count with no name, until Recovery Phrase C is typed. It closes again on Close or at Lock (ADR-0014).
_Avoid_: Private Compartment, locked Compartment, vault

**Shred**:
Destroying a Compartment by deleting its Stores, by the Owner through the Gateway, or by someone deleting its Journal Store directly in the Storage Backend. The rest of the drive keeps working.
_Avoid_: Wipe, purge, delete

### File lifecycle

**Entry**:
A file or a folder in the drive. It keeps the same identity through renames and moves; a file Entry has Versions.
_Avoid_: Item, node, object, alias

**Staged**:
A Version the Gateway has accepted and saved locally but not yet written to the Storage Backend. Saving reports success to the Device at this point. A Staged Version survives a Gateway restart. Deleting a file before its Version is Stored discards that Version; it never reaches the Trash.
_Avoid_: Pending, uploading, queued

**Stored**:
A Version whose Chunks are in the Storage Backend and whose Journal Record is there too, or staged on the Gateway's disk until it goes up (ADR-0018). Only Stored content can be dropped from the Gateway's local disk.
_Avoid_: Synced, uploaded, committed

**Version**:
One saved state of a file Entry's content. Overwriting a file creates a new Version; earlier Versions are kept for 30 days. Restoring an earlier Version creates a new Version with the same content, sharing its Chunks.
_Avoid_: Revision, snapshot

**Trash**:
Where deleted files and folders wait for 30 days before they are permanently purged. Until then they can be restored.
_Avoid_: Recycle bin, deleted items

**Purge**:
Permanently removing an Entry, and with it every Version and every Chunk no other Version uses.
_Avoid_: Delete, erase, wipe

**Expire**:
Permanently dropping one earlier Version once it has been superseded for 30 days. The Entry and its newer Versions stay.
_Avoid_: Purge, prune, trim

**File Password**:
An optional password on one file, applied and checked only in the browser, so not even the Gateway can read that file. A forgotten File Password cannot be recovered, not even with the Recovery Phrase. A file with one is "password-protected".
_Avoid_: Word, lock, locked file, PIN

**Conflict Copy**:
A sibling file created when a save started from a Version that is no longer the file's newest, typically because two Devices edited the same file. Neither edit is lost.
_Avoid_: Duplicate, fork, merge
