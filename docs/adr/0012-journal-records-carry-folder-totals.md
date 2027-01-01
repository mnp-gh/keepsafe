# Journal Records carry each folder's Totals

Each folder, the drive and each Compartment shows two **Totals**, in plaintext bytes with the Trash left out (#165):

- `size`: what its files' newest Versions add up to.
- `versions_size`: every Version its files keep. Versions that share Chunks (restores, copies) are each counted in full.

The Totals are stored in the Journal: each Change carries the new Totals of every folder it altered, keyed by Entry ID, with `""` for the root. A rebuild takes them from there instead of adding up every Version again.

## Rules

- **Written with the Change:** before appending, the Gateway applies the Changes to a trial copy of the Index (as it already does to check they fit). The trial adds each Change's effect to the folders above its Entry, stopping at the root or at the first folder in the Trash. Every folder it touched goes into that Change's `totals`.
- **What counts:** only Stored Versions; Staged ones count once they are Stored. An Entry in the Trash counts in nobody's Totals, but a trashed folder keeps its own, so the Trash can show its size. A Move takes an Entry's Totals off its old folders and adds them to its new ones.
- **Trusted on read:** while replaying, the Index works the Totals out itself and then sets those the Change carries. A folder's Totals are the ones in the newest Change that named it.
- **Snapshots carry them too:** each folder Entry in a Snapshot has its `totals`, and the Snapshot has the root's in `root`. A Snapshot without `root` is from before this ADR. The Index works out every folder's Totals from it once, when it is restored. Changes from before this ADR carry no Totals and are worked out the same way as they are replayed.

## Considered Options

- **Worked out in the Index only, in memory:** the same per-Change work, no change to the stored format, and nothing to drift. Rejected because the Owner wants the Totals saved with what changes them.
- **One `totals` map per Record:** fewer repeats when one Record has several Changes in the same folder. Rejected for per-Change, so a Change's effect stays with it.
- **Recomputing on read and only cross-checking Records:** catches a wrong Total, but repeats the work the stored Totals are there to save.

## Consequences

- Records grow by one Totals pair per folder above each changed Entry, plus the root.
- The Journal is append-only, so a Total written wrongly stays until a later Change in that folder writes it again. Nothing re-derives it on read.
- The Gateway still keeps the running Totals in memory to write them, and still works them out for Journals and Snapshots from before this ADR.
- Snapshots are always written in the `{"entries", "asking", "root"}` form. The bare map of Entries is only read, never written.

## Notes (#418)

- **Telling the two Snapshot forms apart.** A Snapshot in the `{"entries", "asking", "root"}` form is told from the older bare map of Entries by its `asking` key, which no Entry ID can be.
- **The trial copy shares Versions.** The trial copy of the Index copies each Entry but shares its Versions with the real Index, so a Change that alters Versions clones them first, and appends in the trial can't reach the real Index.
- **Walks up the folders are bounded.** Going from an Entry up to the root takes at most as many steps as there are Entries, so a damaged Index with a cycle can't hang the Gateway.
