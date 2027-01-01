*Its Telegram-specific rules (channels, pinning, message IDs) are superseded by [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md); the rest stands.*

# The Journal is a trimmed hash chain in a channel found by a derived title

The drive lives in two private Telegram channels owned by the Storage Account: a **Content Channel** for Chunks and a **Journal Channel** for Journal Records and Snapshots, so a rebuild reads only the small channel and never scans Chunks. Their titles are derived from the Master Key (an HMAC under a fixed label, shortened), so a Gateway starting from an empty disk finds them by listing the account's channels and matching titles, while Telegram learns nothing from the names. The Gateway creates them on the first Unlock after `obsignet login` if they don't exist.

## Journal rules

- A Journal Record holds one or more Changes. The Gateway groups the Changes made within a short window into one record, so a bulk move costs one message, not hundreds.
- Each record carries its own sequence number and the hash of the record before it, both bound into its associated data. A deleted, reordered or altered record makes replay fail closed; a duplicate from a retried send (same sequence number, same content) is skipped. Telegram message IDs are used only to find records, never to order them.
- Only one Gateway writes. Before each append it checks that the channel's newest record has the sequence number it expects, and refuses to write if not, rather than coordinating with a second writer.
- A Snapshot is taken after 1,000 Changes or 24 hours after the first uncovered Change, never at Lock. It records the sequence number and hash it covers, and is pinned in the Journal Channel; if the pin is missing, the Gateway searches backwards for the newest Snapshot.
- After a new Snapshot, records older than the second-newest Snapshot, and older Snapshots, are deleted. The Mirror follows the same trimming.
- Only an Entry in the Trash can be Purged, and one inside a trashed folder is in the Trash only through that folder. Purging a folder therefore records a Purge for each Entry below it before the folder itself.

## Chunk rules

- Each Chunk has a random Chunk ID, which is also its upload name. A Journal Record stores both the Chunk ID and its Telegram message ID. The Mirror uses the Chunk ID as its object key, so it needs no location map of its own.
- A Version's thumbnail (made in the browser) is sealed under that Version's Data Key and sent in the same Telegram message as its first Chunk, so a small photo costs one message, not two. The Journal records where the thumbnail ends.
- Chunks are uploaded before the record that points to them. After each Unlock, the Gateway deletes Chunks no record refers to that are older than 24 hours, and reports Versions whose Chunks are missing as damaged without deleting anything.
- A Chunk is deleted only after the record that stops using it is written, and only once no Version uses it, since restored Versions share Chunks. A delete that fails leaves an orphan for that Cleanup.

## Considered Options

- **Fixed channel titles** ("obsignet-journal"): simplest to find, but tells Telegram what the channel is.
- **One channel for everything**: one less channel, but a rebuild has to page past every Chunk.
- **Order by Telegram message ID alone**: no extra fields, but a deleted record or a duplicate from a retried send goes unnoticed.
- **A truly append-only Journal**: complete history, but the name of a purged file stays in Telegram and the Mirror forever. Trimming is what lets the drive forget.
- **Thumbnails as their own messages**: simpler format, but doubles the messages, and FloodWait on sends is what limits a bulk import. Packing many thumbnails into shared messages was rejected because purging would mean rewriting packs.
- **Telegram message IDs as the only Chunk address**: works for Telegram, but the Mirror and any future backend would need their own location map.

## Consequences

- Deleting the newest records in Telegram can't be detected; nothing outside Telegram anchors the end of the chain.
- A Snapshot carries the whole Index, including old Versions and Trash, so trimming loses no state the drive still uses, only the record of how it got there.
- Swapping out Telegram later means a migration that records new locations for every Chunk.
- Each file is at least one message; small files are not packed together, which keeps purge simple.

## Notes (#418)

- **A record that fails to apply is skipped on replay.** A record is stored even when State rejects one of its Changes, so on replay that failure is logged and replay carries on past it: applying it failed the same way when it was first written, so the rebuilt State matches the one the Gateway had.
- **A failed Snapshot is only logged.** The records are already safe, and the next write tries the Snapshot again.
