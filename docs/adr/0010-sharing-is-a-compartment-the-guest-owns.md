# Sharing is a Compartment whose Telegram channels the Guest owns

The Owner shares with a **Guest** (in v1, their fiancée) through a **Compartment**: a top-level part of the drive with its own Content Store and Journal Store, separate from the drive's own. The Guest signs in through Cloudflare Access with their own email and sees only their Compartments. In Telegram, the Storage Account creates the Compartment's two channels, hands ownership to the Guest (`messages.editChatCreator`, which needs the Storage Account's 2FA password, typed by the Owner for each share and never stored), and stays on as an admin that posts and deletes. The Guest can then **Shred** the Compartment from their own Telegram app, without the Owner or the Gateway, by deleting its Journal channel.

We chose this so the Guest has an exit that doesn't depend on the Owner, and so either of them has an emergency Shred from a phone.

## Rules

- The drive's own Journal never mentions a Compartment. A Compartment's existence and Guest list live in its own Journal, under a header sealed under the Master Key; a rebuild finds Compartments by listing the Storage Account's Stores and opening their headers.
- Data Keys exist only inside Journal Records, so deleting the Journal channel alone leaves the Chunks unreadable, even with the Recovery Phrase. When the Gateway notices, it deletes the orphaned Content Store.
- The Gateway checks for a Shred at Unlock, every 10 minutes and on any failed read or write. On a Shred it deletes everything it holds locally for that Compartment: Staged Versions, read cache, thumbnails and its part of the Index. If only some objects are missing, the affected Versions are reported as damaged, as for the drive's own Stores.
- A Shred from the web app (by the Owner or a Guest, confirmed by typing the Compartment's name) deletes every object in both Stores and leaves the channels, since the Storage Account doesn't own them.
- Channel titles are chosen by the Owner so the Guest can recognise them; Telegram can read them, and they are the Compartment's name in the app. They are the only unencrypted names in Keepsafe. The Gateway finds a Compartment's Stores by their channel IDs, not titles, so a Guest renaming a channel only renames the Compartment.
- Compartments are never Mirrored: a copy in the Owner's bucket would survive the Guest's exit.
- Inside a Compartment a Guest sees everything and adds, and renames, replaces or moves to Trash only what they added. Trash, Versions and File Passwords work as in the drive. Files cross between the drive and a Compartment only by copy, and only the Owner copies.
- Only the Owner Unlocks. A Locked Gateway can't read Guest lists, so it shows any email Cloudflare Access lets through a "locked, ask the Owner" page; the Access policy is the real gate.

## Considered Options

- **A Shared Folder in the drive's own Stores, with access checked by the Gateway**: no new Stores and backend-neutral, but the Guest could never delete anything from Telegram; deleting even one record from the drive's Journal would break its hash chain and the whole drive would fail closed.
- **The Guest as a channel admin with only the "delete messages" right**: the Storage Account keeps ownership, but only an owner gets "Delete channel", so an exit means selecting and deleting thousands of messages by hand.
- **One Store per Compartment (Chunks and Journal together)**: one channel to delete, but a rebuild pages past every Chunk, which [ADR-0007](./0007-journal-layout-in-telegram.md) rejected; deleting the Journal channel alone already makes the Chunks unreadable.

## Consequences

- The Guest can destroy everything in a Compartment, including what the Owner added. Removing a Guest ends their app access but can't take back their Telegram ownership; only they can transfer it back.
- A Storage Account ban loses every Compartment, since none are Mirrored.
- The Guest's Shred from Telegram exists only on Telegram, departing from [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md); the Gateway side stays neutral and only sees Stores vanish. Telegram learns that the Guest's account is linked to the Storage Account's channels.
- Telegram may keep deleted messages server-side, so a Shred guarantees only that what's left is unreadable without the Recovery Phrase and the deleted Journal, not that it is erased.
- "One Owner, the only person who signs in" no longer holds: `auth` admits Guests as well as the Owner.
