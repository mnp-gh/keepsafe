# Compartment names are sealed; their Stores' titles are random

[ADR-0010](./0010-sharing-is-a-compartment-the-guest-owns.md) titled a Compartment's two channels with its name, so a Keeper could recognise them in Telegram. That made the name, for example "Medical records", the only unencrypted name in Keepsafe. Telegram and anyone who can see the Storage Account's channel list could read it, and anyone holding the Storage Account could rename the Compartment. Now the name is sealed under the Master Key, and the Stores get a random title.

## Rules

- A new Compartment's Journal Store holds, beside its header `h`, an object `n`: the name, sealed under the Compartment header key with a Context bound to the Compartment's ID, so a name can't be moved to another Compartment. `n` is written before `h`, so a Compartment is never found without its name.
- Both Stores share one random title, 16 hex characters. The Journal Store's ends in " · Journal" as before, so a Keeper can still pair the two and knows which one to delete to Shred.
- A Compartment whose `h` opens but has no `n` was made before this ADR. Its Content Store's title is still its name, with control and bidi characters stripped, and the Keeper renaming the channel still renames it. Nothing is migrated.
- **Rename** (#291) is the Owner's alone, from the Compartment's ⋯ sheet, with the name rules for Entries. A name another open Compartment has is refused. The Gateway puts a new `n`, then deletes the old ones, so a rename that breaks off leaves the old name, or both. When there are several, the newest `n` that opens is the name. A Compartment made before this ADR gets its first `n` on rename, and its titles stay. A secure Compartment is renamed only while the secure Compartments are open.
- A Compartment whose `n` won't open is logged and left out, like any other Compartment that fails to open. It never falls back to the title, which the Storage Account's holder controls.
- In the web app, the Owner's actions sheet for a Compartment has **More details**, showing the Storage Backend title and ID of its Content Store and Journal Store. Only the Owner gets them. A Keeper who wants to Shred from Telegram asks the Owner which channel is the Journal.

## Considered Options

- **Name in the header `h`**: one object fewer, but a future rename would have to rewrite the header that marks the Store as a Compartment.
- **Name as a Journal Change**: renames would fall out of the history, but it needs a new Change kind and state for something nobody can do yet.
- **Retitling existing Compartments at Unlock**: every Compartment would be covered, but a handed channel may refuse a retitle from the Storage Account, and the Keeper would find their channels renamed without warning.
- **Titles derived from the Master Key**, like the drive's own Stores: Compartments are found by their headers, not titles, so a derivation adds nothing.

## Consequences

- Telegram can still see how many Compartments there are, which two channels belong together, which one is the Journal, and who the Keeper is. It no longer sees their names.
- A Keeper sees only the random titles in Telegram, and needs the Owner to tell them which Compartment is which.
- Older Compartments keep their plaintext titles until they are Shredded.
