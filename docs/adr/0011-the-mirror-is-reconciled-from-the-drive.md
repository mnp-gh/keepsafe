# The Mirror is a second backend, reconciled with the drive in the background

The **Mirror** is a Cloudflare R2 bucket, or the drive's archive account (#546), holding a second copy of the drive's Journal Store, its Snapshots, and the Chunks of Mirrored Folders, so the drive survives a Storage Account ban. It is a second Storage Backend behind the same `internal/storage` interface ([ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md)): `internal/storage/r2`, where a Store is a key prefix (the Store's derived name) and a ref is the object's key, which is its name. Telegram stays the source of truth ([ADR-0001](./0001-telegram-is-the-source-of-truth.md)); the Mirror never decides what the drive holds.

We chose this so the Mirror needs no format of its own: its objects are the same sealed objects under the same names, and recovering from it is a rebuild like any other.

## Rules

- **What is Mirrored:** every Journal Record and Snapshot in the drive's Journal Store, and every Chunk of every Version the drive still keeps under a Mirrored Folder: current Versions, older Versions and Trash, for as long as the drive keeps them. A Compartment is Mirrored the same way (#546), whole or by its Mirrored Folders, always with its whole Journal, into two Stores of its own named from the Master Key and its ID (`mirror-content/<id>`, `mirror-journal/<id>`). The drive's Journal records each Compartment with anything Mirrored (`mirror-compartment`, with `whole`), written when the Owner Mirrors it whole or marks its first folder, and dropped (`unmirror-compartment`) by the pass that has emptied its Stores once nothing in it is Mirrored; a Shred empties them too. A secure Compartment is reconciled only while it is open.
- **Reconciled, not queued:** the Gateway keeps no Mirror state of its own. After each rebuild and after each Journal Record it writes, it lists the Mirror, works out what should be there from the Index, copies what is missing and deletes what is not wanted. Backfill when a folder is marked, deletes when Versions expire, the Journal is trimmed or a folder is unmarked, and catching up after R2 was unreachable are all the same pass.
- **Present means exact:** a listed object counts only once, and only at its wanted size and, where both sides know it, SHA-256 (#228). A torn copy or a duplicate is deleted after the copies.
- **After Stored:** a Version is Stored once it is in the Storage Backend, as before. Mirroring follows in the background, so an R2 outage never stalls a save; it is retried on the next pass. `GET /status` reports how many objects the Mirror is behind.
- **Copied from the Storage Backend:** Chunks are read through the read cache, as a download would read them, and uploaded unchanged. New saves and backfill take the same path.
- **Target:** the bucket named in `config.json`, or the drive's **Archive account** (#546), one at a time, as the drive's Journal last said (`mirror-target`). On the archive account the Mirror keeps two Stores of its own next to the drive's, named from the Master Key (`mirror-content`, `mirror-journal`), so a pass never deletes the drive's own pieces there. While the Mirror goes to the archive account, the bucket is left alone and the drive can't be left without an archive account. Choosing another archive account rebuilds the Mirror there on the next pass; the old copies stay on the old account until the Owner deletes them.
- **Credentials:** the R2 bucket and account are named in `config.json` under `"mirror": {"r2": {...}}`. The access key is entered in `obsignet login` (the adapter implements `storage.Interactive`) and sealed under HKDF(Master Key, `keepsafe/v1/backend/r2`), so it is unreadable while Locked.
- **Recovery:** `obsignet restore`, from the bucket, or `obsignet restore account <id>`, from the archive account (`telegram` for the Storage Backend; #546), starts the Storage Accounts itself. It rebuilds the Index from the Mirror and the Recovery Phrases, and puts each Mirrored Chunk whole, as One copy, on the highest account in the drive's order with room. It starts the Journal with a Snapshot recording where they are now, on the Journal Accounts through the Storage Backend's Journal Store. Repair re-codes after the next Unlock. Versions outside Mirrored Folders are reported as damaged, as for missing Chunks today. Archive folders' files on the archive account stay where they are. Mirrored Compartments come back in new Stores with their files and Guests: on their chosen accounts that survived, or every account, asking for phrase C only for a secure one.
- **A restore never writes to the Mirror:** it reads it through a read-only Store, so opening the Journal there can't add a Snapshot to it. The Gateway's next pass copies the new Journal to the Mirror.

## What this does not change

- The Mirror learns no more than Telegram does: random Store and Chunk names, and the count of Journal objects.
- The Mirror's key for a Chunk is its Chunk ID, so Journal Records still store only the Storage Backend's ref ([ADR-0007](./0007-journal-layout-in-telegram.md)).

## Considered Options

- **A persisted queue of pending copies and deletes**: no listing on each pass, but one more piece of sealed state in `data_dir` that can drift from the drive, and a separate path for backfill.
- **Copying fresh saves from Staging**: less Telegram download traffic, but a second path, and Staged files kept until the Mirror catches up.
- **Stored only once in both backends**: Mirrored files are never in Telegram alone, but an R2 outage stalls saves to Mirrored Folders.
- **Chunks only, without the Journal**: a smaller Mirror, but its Chunks can't be found or opened without Telegram, so it doesn't survive a ban.
- **Current Versions only**: smaller, but a restore loses Versions and Trash.
- **The Mirror in the archive account's own Content Store**: no second copy of a Chunk already there, but a pass could no longer delete what it doesn't want without telling the drive's pieces apart (#546).
- **The R2 key in an environment variable**: simpler, but it sits in plaintext on the host.

## Consequences

- Each pass lists the Mirror; at a personal drive's object count that is a few list calls.
- Mirroring a large folder downloads it from Telegram once.
- Each copy holds one object, up to a 128 MB Chunk, in memory. It could be streamed if memory gets tight.
- Deletes follow the drive, so the Mirror is no protection against the Owner deleting something and waiting out the 30 days, nor against a Journal that a bug writes wrongly.
