*Since #546 (2027-01-01) a Compartment can be Mirrored, whole or by its Mirrored Folders, always with its whole Journal ([ADR-0011](./0011-the-mirror-is-reconciled-from-the-drive.md)); the drive's Journal records which. "Compartments are never Mirrored" below held only while a Keeper's exit had to leave no copy.*

*Since #485 (2027-01-01) there are no Keepers: nothing is handed over, and only the Owner Shreds from the app. A `handed` Change in an old Journal is still read, and a channel handed before then is emptied, not deleted, at a Shred. The Keeper rules below are history.*

*Since #361 ([ADR-0017](./0017-file-contents-are-erasure-coded-over-storage-accounts.md)), with Storage Accounts listed, Compartments live on the accounts and can't be handed to a Keeper; only ones already handed stay on Telegram. #182 removes the Keeper.*

*Its rule on channel titles is superseded by [ADR-0015](./0015-compartment-names-are-sealed.md) for Compartments made after it: names are sealed and titles are random.*

# Sharing is a Compartment whose Telegram channels a Guest can own

The Owner shares with a **Guest** (in v1, their fiancée) through a **Compartment**: a top-level part of the drive with its own Content Store and Journal Store, separate from the drive's own. The Guest signs in through Cloudflare Access with their own email and sees only their Compartments. In Telegram, the Storage Account creates the Compartment's two channels, titled with its name and its name plus " · Journal". For each Guest, the Owner chooses whether to also make them the Compartment's **Keeper**: then the Storage Account hands ownership of both channels to the Guest's Telegram @username (`messages.editChatCreator`, which needs the Storage Account's 2FA password, typed by the Owner for each hand-over and never stored), and stays on as an admin that posts and deletes. The Keeper can then **Shred** the Compartment from their own Telegram app, without the Owner or the Gateway, by deleting its Journal channel. Other Guests use the Compartment only through the app.

We chose this so a Guest who wants it has an exit that doesn't depend on the Owner, and so either of them has an emergency Shred from a phone, while the Owner can still share without giving anyone the power to destroy a Compartment.

## Rules

- The drive's own Journal never mentions a Compartment. Its Journal Store holds a header object `h`, sealed under the Master Key, naming the Compartment's random ID and its Content Store's ID; a rebuild finds Compartments by listing the Storage Account's Stores and opening their headers. Guests and hand-overs are Changes in the Compartment's own Journal, which is sealed under a key derived from the Master Key and that ID.
- A Compartment has at most one Keeper, and only while no one else has been handed a channel. The Content channel is handed first, so a hand-over that fails half-way never gives the Shred without the files; a retry hands only what is left. A Guest can be made the Keeper later.
- Data Keys exist only inside Journal Records, so deleting the Journal channel alone leaves the Chunks unreadable, even with the Recovery Phrase. When the Gateway notices, it deletes the orphaned Content Store.
- The Gateway checks for a Shred, meaning its Journal Store is gone, at Unlock, every 10 minutes and after any failed read or write. On a Shred it deletes the orphaned Content Store and everything it holds locally for that Compartment: Staged Versions, read cache and its part of the Index. Each Compartment keeps a note on the Gateway's disk, sealed under the Master Key, naming its two Stores, so a Shred done while Locked is cleaned up at the next Unlock. A Journal Store that still exists but won't open is not a Shred: it is logged and left alone. If only some objects are missing, the affected Versions are reported as damaged, as for the drive's own Stores.
- A Shred from the web app (by the Owner or the Keeper, confirmed by typing the Compartment's name, compared as file names are) deletes the Journal Store first, so what is left is unreadable as soon as it is gone, then the Content Store. Channels the Storage Account still owns, because there is no Keeper, are deleted; a Keeper's are emptied and left, since only the Keeper can delete them.
- Channel titles are chosen by the Owner so the Guest can recognise them; Telegram can read them, and they are the Compartment's name in the app. They are the only unencrypted names in Obsignet. The Gateway finds a Compartment's Stores by their channel IDs, not titles, so the Keeper renaming a channel only renames the Compartment.
- Compartments are never Mirrored: a copy in the Owner's bucket would survive the Keeper's exit.
- Inside a Compartment a Guest sees everything and adds, and renames, moves (anywhere in it), replaces, moves to Trash or restores only what they added. A file counts as added by whoever saved its newest Version, so the Owner saving over a Guest's file takes it out of their hands; a folder counts as added by whoever made it. Delete Permanently, Empty Trash and restoring an earlier Version are the Owner's alone. Trash, Versions and File Passwords otherwise work as in the drive, and the daily Tidy runs in each Compartment. Files cross between the drive and a Compartment, or between Compartments, only by copy, and only the Owner copies. A copy takes a file's newest Stored Version, or a folder with everything in it outside the Trash, and is Staged and then Stored in the background by copying the sealed objects unchanged, so nothing is decrypted.
- Only the Owner Unlocks. A Locked Gateway can't read Guest lists, so it shows any email Cloudflare Access lets through a "locked, ask the Owner" page; the Access policy is the real gate.

## Considered Options

- **A Shared Folder in the drive's own Stores, with access checked by the Gateway**: no new Stores and backend-neutral, but the Guest could never delete anything from Telegram; deleting even one record from the drive's Journal would break its hash chain and the whole drive would fail closed.
- **The Guest as a channel admin with only the "delete messages" right**: the Storage Account keeps ownership, but only an owner gets "Delete channel", so an exit means selecting and deleting thousands of messages by hand.
- **One Store per Compartment (Chunks and Journal together)**: one channel to delete, but a rebuild pages past every Chunk, which [ADR-0007](./0007-journal-layout-in-telegram.md) rejected; deleting the Journal channel alone already makes the Chunks unreadable.

## Consequences

- The Keeper can destroy everything in a Compartment, including what the Owner added. Removing the Keeper ends their app access but can't take back their Telegram ownership; only they can transfer it back. A Compartment without a Keeper has no exit outside the Gateway.
- A Storage Account ban loses every Compartment, since none are Mirrored.
- The Keeper's Shred from Telegram exists only on Telegram, departing from [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md); the Gateway side stays neutral and only sees Stores vanish. Telegram learns that the Keeper's account is linked to the Storage Account's channels.
- Telegram may keep deleted messages server-side, so a Shred guarantees only that what's left is unreadable without the Recovery Phrase and the deleted Journal, not that it is erased.
- "One Owner, the only person who signs in" no longer holds: `auth` admits Guests as well as the Owner.

## Notes (#418)

- **A Compartment on the Storage Accounts is never cleaned up as Shredded while Locked.** Its note on the Gateway's disk names no Journal Store, since only the Owner can Shred it, from the web app while Unlocked, and that Shred deletes everything itself.
