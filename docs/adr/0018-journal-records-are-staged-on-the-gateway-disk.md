# Journal Records are staged on the Gateway's disk and go up in the background

Every switch, rename, move or new folder used to wait for its Journal Record to reach both Journal Accounts: a 100 ms Window, a List of both accounts to catch a second writer, then a Put to both, with `drive.mu` held the whole time, so taps queued one behind another (#577, #588). Now a Journal Record is written to the Gateway's disk first and the call answers at once. It goes up in the background, the way Staged Versions do (#590).

## Rules

- **Staged first.** `Journal.Append` seals the Record exactly as before, in its place in the chain, writes those sealed bytes to the Journal's staging directory (synced, through `atomicfile`), applies the Record to the State and returns. The sealed Record is already sealed under the Journal's keys and bound to its place in the chain, so nothing new seals it at rest. Its file name is the Record's name, `r-<n>`, which is all the Journal Store reveals too.
- **No Window when staging.** Each Append is its own Record, so a tap costs a disk write, not 100 ms.
- **Where:** `data_dir/journal` for the drive, `compartments/<id>/journal` for each Compartment, beside its Staging, so a Shred removes it too. Directories are made `0700`.
- **Up in the background, in order.** `Journal.Run`, one per Journal for the Unlocked period, takes every Record waiting, lists the Journal Store once, then puts the Records oldest first, deleting each file once its Put succeeds. A failure is tried again for ever, one second after the first and at most a minute apart.
- **The second-writer check still runs before each upload.** It compares the Journal Store with the newest Record that went up, not the newest staged. A Record of ours already there with the same bytes, from a Put that answered with an error, counts as up.
- **A second writer found at upload** stops the uploads, and the Journal takes no more Changes until the next Unlock. What is staged stays on disk.
- **A restart keeps them.** At the next Unlock, the Journal replays the Journal Store, then the staged Records after it, and uploads them first. A staged Record already in the Journal Store with the same hash is deleted from disk. If the staged Records no longer fit the chain, because another writer moved the Journal Store past them, none of them is applied. They are moved to `aside/<time>/` under the staging directory, for recovery by hand, never dropped, and the Journal takes no more Changes until the Unlock after.
- **Unused Chunks are deleted once the Record that freed them has gone up**, not when it is staged, so a lost disk can't leave the Journal Store pointing at deleted Chunks.
- **Snapshots go up after the Records they cover.** A Snapshot's upload waits for them, and `Journal.Snapshot` waits for every Record staged before it.
- **A Journal is never moved (#360, #424) while Records wait.** `Journal.Move` waits for them to go up to the old Store first. At Unlock, a Journal with staged Records stays where it is until the next Unlock, the drive's and a closed Compartment's alike.
- **`Recorded` fires when a Record is staged, and again when it goes up**, so the Mirror copies it.
- **Lock waits up to 30 seconds** for the Records to go up, and then, only if they did, up to 30 seconds for Snapshots (#191). What is left goes up at the next Unlock.
- **More shows it on the Staging line:** *Saving changes…* while any Journal has Records waiting, *Changes not saved to the accounts for N min* once the oldest has waited 10 minutes, and an error once a Journal has stopped. There is no cap on how many Records may wait.
- **Accepted loss.** If the Gateway's disk is lost before a Record goes up, the Changes in it are lost.

## Consequences

- Staging drops a Version once its Chunks are uploaded and its Record is staged, so for a few seconds its Journal Record is only on the Gateway's disk.
- A Secure Compartment closed by hand stops its uploads without waiting. Its Records go up when it is next opened.
- Journals opened without a staging directory (`obsignet restore`, the Mirror's restore, tests) write straight to the Journal Store as before, Window included.

## Considered Options

- **Stop holding `drive.mu` across the network** (#588, fix 1): Records would still wait for the network; only their queueing would go.
- **Stop listing before every Record** (#588, fix 2): saves one List, but a second writer is caught later, and the Put still waits.
- **Stage Changes and seal them into one Record at upload time:** fewer objects, but a Record has one time, and the Index stamps Changes with it, so a rebuild would disagree with the live Index.
- **Drop staged Records a second writer makes unfit:** simpler, but silently loses Changes the Owner was told were saved.
