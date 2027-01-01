# The Storage Backend is a neutral object store; the Journal orders by object name

The Gateway talks to its Storage Backend only through `internal/storage`: a **Store** is a named set of objects, with `Put(name) → ref`, `Get(ref, range)`, `Delete(refs)` and `List`. A `ref` is an opaque string the backend chooses. There are no message IDs, no ordering by the backend and no pinning. Telegram is one adapter (`internal/storage/telegram`, where a Store is a private channel and a ref is a message ID); Cloudflare R2 for the Mirror, S3 or a local disk fit the same interface without imitating Telegram. This replaces the Telegram-specific parts of [ADR-0007](./0007-journal-layout-in-telegram.md); its hash chain, trimming, derived names and Chunk rules otherwise stand.

We chose this so that no third-party service is built into the core: swapping Telegram, or adding the Mirror, is a new adapter and a line in `main.go`.

## Rules that replace ADR-0007's

- The two Stores are the **Content Store** and the **Journal Store** (once the Content and Journal Channels). Their names are derived from the Master Key as before, under the labels `keepsafe/v1/store-name/content` and `/journal`.
- Journal Records are named `r-<n>` and Snapshots `s-<n>` for the record `n` they cover, with `n` zero-padded to 20 digits. Listing the Store and sorting by name gives the order; a rebuild starts from the newest `s-` that opens, trying older ones if it is damaged. The name only finds a record: its sequence number and the previous hash are still bound into its associated data, so a renamed, missing or reordered record still fails closed.
- The second-writer check looks for any `r-` newer than the last record this Gateway wrote, instead of the channel's newest message.
- After a new Snapshot, the records the previous Snapshot covers, and older Snapshots, are deleted by name.
- A Chunk in a Journal Record stores its Chunk ID (also its object name, and its key in the Mirror) and the backend's `ref`, instead of a Telegram message ID.
- Each backend seals the credentials it keeps on disk under its own key, HKDF(Master Key, `keepsafe/v1/backend/<name>`), replacing the Telegram session key of [ADR-0005](./0005-telegram-session-sealed-under-master-key.md).
- `config.json` names the backend by a section of its own, `"storage": {"telegram": {...}}`, which only that adapter reads. A backend that needs a one-time login at a terminal implements `storage.Interactive`, which `obsignet login` runs.

## The Telegram adapter

- A Store is a private channel titled with its name. Each object is a document message, and its ref is the message ID. The Storage Account may keep a Store in a channel it created, or in one it administers with the rights to post and delete messages.
- A send carries a random `RandomID`, and a retry after a `FLOOD_WAIT` resends the same request, so Telegram drops a duplicate instead of posting the object twice.
- Reads use `upload.getFile` with `precise`, whose offset and limit must be whole KiB, and no request may cross a 1 MiB boundary. A read is cut into such windows, a few fetched at once (#472).
- Reads go only to the account's home data centre, where its uploads live. A `FILE_MIGRATE` answer is not followed; that is needed only if a Chunk ever lives elsewhere.
- File references expire. A read whose reference has expired looks the message up again, once per read, and then fails.
- Deletes go in batches of at most 100 messages, the most one `channels.deleteMessages` takes.

## What this does not change

- The backend still learns nothing from names: Store names look random, Chunk names are random, and Journal names reveal only how many records and Snapshots exist, which a backend sees from the object count anyway.
- Chunks stay at most 128 MB, a format choice rather than a property of any one backend.

## Considered Options

- **Keep the Telegram-shaped interface and let other adapters emulate it**: no work now, but every backend would have to fake ordered message IDs and pinning.
- **Opaque derived names plus a rewritten `head` object**: hides even the count of records, but needs every backend to replace an object in place, which Telegram can't do.
- **Chunk ID as the only address, each adapter keeping its own name→location map**: nothing backend-specific in the Journal, but the Telegram adapter would list the whole Content Store at every connect.
- **Wait for the Mirror (M5) to show what a second backend needs**: the stored format would then change after real data exists.

## Consequences

- The stored format changed (object names, `ref`, store-name and credential labels). Only test data existed, so there is no migration; test drives log in again and start fresh.
- Moving a drive to another backend means copying every object and recording new refs, as ADR-0007 already said of Telegram.

## Notes (#418)

- **Putting again under the same name replaces.** On a Store that refers to objects by name, as the Storage Accounts do, a ref is the object's name, so putting an object again replaces it. Code that puts a new copy of an object and then deletes the old ones, as a Compartment's header and name are replaced, leaves out any ref that is the name itself, or it would delete the new copy.
- **A bad cached block is read again.** If a download's Chunks fail to open, the Gateway drops that Version's Chunks from the read cache and reads once more from the Storage Backend, so a damaged copy on the Gateway's disk never makes a good file unreadable.
