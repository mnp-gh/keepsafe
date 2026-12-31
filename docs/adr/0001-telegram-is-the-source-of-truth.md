# Telegram is the source of truth; the Index is disposable

> **Since #360** ([ADR-0017](./0017-file-contents-are-erasure-coded-over-storage-accounts.md)), the source of truth is the two **Journal Accounts**: the Journal moves there at the first Unlock where both can be reached. "Telegram" below then reads "the Journal Accounts". The Index is still disposable.

Everything needed to rebuild the drive (folders, names, Versions, Trash, Chunk locations) is written to Telegram as encrypted Journal records and periodic Snapshots, and the Gateway's Index is only a cache rebuilt by replaying them. We chose this over a Teldrive-style design, where a local database is authoritative and Telegram holds anonymous chunks, so that losing the home-lab server loses access but never data.

## Considered Options

- **Database is authoritative (Teldrive model)**: simpler writes, but a lost or corrupted database leaves an unreadable pile of chunks.
- **Metadata in Chunk captions, edited in place**: no separate log, but rebuilding means scanning every Chunk, and the history needed for Versions and Trash is lost on each edit.

## Consequences

- "Rebuildable from Telegram" means Telegram plus the Owner's Recovery Phrase ([ADR-0002](./0002-gateway-encrypts-not-devices.md)); everything in Telegram is ciphertext.

- Changes cost extra Telegram messages (Journal Records, each holding one or more Changes), so they are subject to the same FloodWait limits as uploads. Grouping Changes into one record keeps bulk moves and deletes from costing one message each.
- Rebuild time grows with the Journal, so Snapshots are what keep recovery fast.
