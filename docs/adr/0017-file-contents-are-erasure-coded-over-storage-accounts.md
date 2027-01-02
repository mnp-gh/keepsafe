# File contents are erasure coded over many storage accounts through an rclone sidecar; the Journal is written to two

The drive can now use many **Storage Accounts** at once: Google Drive accounts, S3-style buckets (Backblaze B2, Oracle Object Storage…), Koofr and other services rclone supports, alongside today's Telegram account. Each Chunk is **erasure coded**: cut into k data pieces and m parity pieces, each on a different account where room allows, so that any k of them rebuild it. The default is 4+2, which survives losing any 2 accounts and uses 1.5× the space. Two accounts are **Journal Accounts**: every Journal record is written to both. The Gateway reaches every account except Telegram through **rclone**, run as a sidecar container. Obsignet keeps its own Journal, placement and coding; rclone only puts, gets, lists and deletes objects (#354).

We chose this so that adding room needs only a new free account, not new code. It also means losing any one or two of those accounts, which free services close or ban without warning, loses nothing.

## Rules

### Accounts

- **The account list** is in `config.json` under `"accounts"` (per Owner later; see below). Each entry has a short ID the Owner chooses and never reuses, an rclone backend type, and its non-secret options, such as bucket, region or endpoint. Two entries are marked `journal`: here the main Google Drive account and one account on another service. Journal Accounts hold file pieces too.
- **Credentials** are held by the Gateway alone. Each account's secrets are entered with `obsignet login <account>`. That is an access key, or, for Google Drive, the token from `rclone authorize "drive"`, run on any computer with a browser. They are sealed like every backend's credentials, under the pair HKDF(A, `keepsafe/v2/backend/account/<id>/aes`) and HKDF(B, `keepsafe/v2/backend/account/<id>/xchacha`) (two roots, #246; corrected in #358). The config names each account's secret options, and `obsignet login account <id>` asks for each one. One OAuth client serves any number of Google accounts, each with its own token. It uses the `drive.file` scope and is published, since a client left in Testing gets refresh tokens that expire after 7 days.
- **Free room:**
  - **Drive-style services:** rclone's `operations/about`, read at Unlock and every few minutes, less what the Gateway has started storing there since.
  - **Buckets:** they don't report it, so their entry gives the free-tier size and the Gateway counts what it has stored.
  - **Journal Accounts:** about 1 GB is kept free for the Journal.
  - **Telegram:** has no limit, but is used only as overflow.

### The sidecar

- **What runs:** `rclone rcd`, pinned by image digest, in the Gateway's compose project, on an internal network the two share with nothing else. It runs with no config file. Its rc API needs a password from the compose `.env`.
- **At Unlock** the Gateway:
  1. creates each account's remote in rclone's memory with `config/create`;
  2. creates a `combine` remote with one directory per account;
  3. serves that with `serve/start type=s3`, under an S3 key it makes fresh at each Unlock.
- **At Lock** the Gateway stops the server and deletes the remotes. After a restart rclone holds nothing until the Owner Unlocks.
- **Drive-like accounts keep everything under one `Obsignet` folder** at their root (#436), the `combine` remote's upstream for them being `acct-<id>:Obsignet`. Stores kept at the root before move into it at Start with rclone's `sync/move` (server-side), and an account with any left behind is left out of that Unlock as failing.
- **An account added while Unlocked** (#431, Google Drive from the browser): the Gateway creates its remote, recreates the `combine` remote with it, clears rclone's remote cache, and restarts the S3 server under the same key, so the Stores already open keep working. Such accounts are listed in a sealed file in `data_dir`, not in the Journal, because the Journal is on the accounts and their logins are needed first.
- **Refreshed tokens:** rclone refreshes OAuth access tokens in memory, and the Gateway reads them back with `config/get` and seals them again.
- **The Gateway speaks S3 to the sidecar.** An account is a bucket; a Store is a key prefix, its derived name, as for the Mirror in [ADR-0011](./0011-the-mirror-is-reconciled-from-the-drive.md); a ref is the object's key. Telegram keeps its own adapter. A listing is read to its end even after an error, as minio-go requires of its listing channel.

### Coding and placement

- **Coded after sealing, per Chunk.** A Chunk is sealed exactly as before and then cut into pieces, so services see only ciphertext.
  - The code is systematic Reed-Solomon. The data pieces are plain consecutive slices of the sealed Chunk, so a read or a seek fetches only the slice it needs. Parity pieces are read only when an account fails.
  - The AEAD tag still checks the whole Chunk once rebuilt. A SHA-256 per piece (#228) shows which piece is bad.
  - Chunks stay at most 128 MB: under 4+2, that is six 32 MB pieces.
- **The scheme is a setting of the drive and of each Compartment.** It defaults to 4+2. A Compartment can also opt out of coding altogether, so its files are kept as One copy. Only schemes the accounts with room can hold are offered, such as 6+2, 6+3 or 8+3. Each Version records its scheme, so a change applies to new files only unless the Owner converts the stored ones too (#626, below).
- **The scheme setting (#362, as built):** a `scheme` Journal Change, so it follows the drive and each Compartment through rebuilds and restores. More shows the drive's under Storage Accounts, with **Change protection**; a Compartment's is under **Protection** in its ⋯ menu. 4+2 is always offered, and 4+1, 3+2 (#434), 6+2, 6+3 and 8+3 once that many accounts have room; a Compartment may also choose One copy, each Chunk whole on the account with the most room. Coding puts at most Parity pieces on one account, so it needs (Data+Parity)/Parity accounts, rounded up, before falling back to copies.
- **Converting stored files (#626, as built):** changing the scheme asks what happens to the files already stored: new files only, or convert them too. They can also be converted later, or converting stopped, from More or a Compartment's **Protection**. The `scheme` Change has a `convert` field for this, so a conversion goes on after a restart or a rebuild, and an older Gateway reads it as new files only.
  - The repair pass codes each Chunk anew, about 1 GB a pass, as the movement `convert`. It reads every new piece back before the Replace. New pieces are named with their scheme (`<chunk>.6+3.0`), because the same names would overwrite the old pieces on accounts whose references are names, and a stop midway could lose the Chunk.
  - Without room it waits, More says so, and it goes on once there is some. Stopped, what is converted keeps the new scheme and the rest the old. Once nothing is left, it turns itself off with one more `scheme` Change.
  - Folders with their own choice, and archived and cold files, stay as they are.
  - Leaving One copy used to code every stored file at once. Now a deliberate one copy stays, counted as less protected, until it is converted or has to move. One copy on Telegram is still coded, as it may be there for want of room, unless it is from before the Compartment left One copy.
- **Folders keeping one copy (#362, as built):** a `keep` Journal Change on a folder, `one-copy` or `coded`, or empty to follow its folder. New files take the nearest choice from their folder upward, and with none, the drive's or Compartment's scheme. `coded` lets a subfolder go back to coding inside a folder that keeps one copy; where the space itself keeps One copy, it means 4+2. The Owner switches it in a folder's ⋯ menu ("Keep one copy of new files"), offered wherever new files go to the accounts; the API is `PUT /entries/{id}/one-copy` with `{"one_copy": true}`, and the listing marks such folders `one_copy`. New files only.
- **The repair pass (#362, as built):** `Files.Repair`, run for the drive and each open Compartment on the accounts a minute after Unlock, then daily and a minute after an account starts, fails, comes back, fills up or has room again. From the Index and one listing of every account it:
  - rebuilds a piece or copy that is lost: gone from an account that answers, or on an account no longer in config.json. One on an account that can't be listed, or didn't start, is waited for;
  - re-puts, where it is, an object it reads that fails its SHA-256;
  - spreads a coded Chunk's second piece on an account, or its piece on Telegram, to an account holding none, once one has room;
  - codes by the scheme of where it is now (its folder's choice, else the space's) a large Chunk kept as copies, or one copy on Telegram, for want of room; a small one gets its 3 copies on accounts. Where One copy is wanted, the copy on Telegram moves to an account;
  - makes pieces, or a small file's 3 copies, one copy where One copy is wanted and some must move, off an account unticked, draining or lost, but can't all be placed on the accounts allowed (#607). Those that needn't move, or that fit, stay as they are. Changing the scheme, or One copy on a folder (#627), starts a pass at once, as changing the accounts does.

  A Version's thumbnail is kept, moved and counted as a small file's Chunk is (#630): 3 copies, or 1 under One copy, wherever its file is, one added later too. So an account isn't empty, and can't be removed, while it holds one, and a file counts as left in *Moving now* until its thumbnail has moved. Two things differ: a cold file's thumbnail doesn't go to the archive account, and a thumbnail alone never makes its Version less protected or Damaged.

  Each Chunk moved is a `replace` Journal Change carrying the Chunk's new Scheme and Places, which every Version with it takes; the objects it no longer uses are deleted as for any Change. Whole Chunks from before accounts, deliberate One copy Chunks and small files' 3 copies stay as they are, but for the forced moves above. To tell a Chunk put on Telegram for want of room from an older whole one, it is now recorded as one copy on account `""`; any stored that way before this change is left whole. `/status` gives `less_protected`, the Versions the last passes left less protected than their scheme, which More shows as **Repair**.
- **Each account's speed (#615, as built):** every object sent to and read from an account is timed, and `/status` gives its `speed`, down and up apart over the last minute, only while it is transferring. It is what the Gateway sees through the sidecar and the proxy, not the service's own limit. **Test speed** in an account's sheet (`POST /accounts/{id}/speed-test`, `/backend/speed-test` for Telegram) sends a random 16 MB file to its `activity` Store, for Telegram to the drive's Content Store, reads it back and deletes it. It answers at once, and `speed_test` in `/status` has the result.
- **Draining and the activity write (#363, as built):** `"draining": true` on an account in config.json leaves it out of the rooms new pieces go to, and the repair pass moves its pieces and copies to accounts that aren't draining while it still answers, as it does lost ones. Each pass reports the bytes every account holds; `/status` gives a draining account's `left`, and More shows "Draining · 3 GB left" or "Draining · empty". At each Unlock, then weekly, every account that is ok gets a small object written to its `activity` Store and deleted, so a free service that closes idle accounts sees it used.
- **Removing an account (#363, as built):** More → Storage Accounts → **Remove an account**, for the Owner. It records a `remove-account` Change, with the account's ID, in the drive's Journal, so it survives rebuilds and restores; the Index keeps the list in its Snapshot under `removed`. At Unlock, and after each removal, the accounts take that list: a removed account counts as no longer listed, so the repair pass rebuilds what it held, and it takes no pieces and isn't touched. config.json may go on listing it, and More shows it as Removed. Since #545 a working account is removed only once it is draining and empty by the last repair passes (`409` otherwise, saying why); a failing one (state not `ok`) is removed at once, confirmed by its name as typed (`{name}`, a wrong name `409`), its delete skipped with the note, and repair rebuilds what it held; every account has a Drain switch in its sheet (`PUT /accounts/{id}/draining`, recorded as `drain-account` in the drive's Journal, as Telegram's since #438). Obsignet's data on it is deleted as it is removed: a drive-like account's Obsignet folder, a bucket service's Stores, a Telegram account's channels, and its sealed secrets on the Gateway (token, password or Telegram session). One that can't be reached within a minute is removed all the same, with the delete skipped; the answer says `{"unreached": true}` and More says it couldn't reach it. A Journal Account is refused (`409`) until a third account is marked journal, which part 3 builds. The API is `POST /accounts/{id}/remove`.
- **Removing Telegram, the drive's own (#545, as built):** offered in the same sheet once it is draining, empty by the last repair passes, and neither the drive's Journal nor any Compartment's is on it, with no secure Compartment Closed (their pieces wouldn't be counted); otherwise `409` says which. It is confirmed by typing its shown name, as Shred is (`POST /backend/remove {name}`, a wrong name `409`). The drive's Journal records `remove-account` with account `""`, every channel the Telegram account made is deleted (the drive's Stores, the old Journal channel kept since #360, Compartments' channels), and `telegram-removed` is written in the data directory and `telegram-session` deleted. The drive then opens again without Telegram, as at every later Unlock: the Storage Backend is `storage.None`, empty and refusing writes, and the Journal is read from the two Journal Accounts in config.json. A config.json with no `storage` section runs the same way from the first Unlock, so a new drive needs no Telegram (#545); More then says when every account is full and uploads wait in Staging.
- **A folder can choose One copy** in its ⋯ menu instead of coding: each Chunk whole, on one account. Subfolders follow unless set themselves, and the setting is a Journal Change.
- **Small files**, under 1 MB, get 3 full copies on different accounts instead of pieces, which survives the same 2 losses with fewer requests.
- **Placement:**
  - All of a Version's Chunks use the same set of accounts, so losing accounts damages as few files as possible.
  - The set is the accounts with the most free room, one piece each. Accounts that are full or failing are left out.
  - Telegram throttles, so it is overflow only. It takes a piece only when too few other accounts have room, at most one piece of a Version, and always a parity piece, so normal reads never wait on it.
  - When even with Telegram too few accounts have room, an account may hold 2 pieces (2+2+1+1 for 4+2). The space stays 1.5×, but the Version survives only 1 lost account.
  - Below 3 accounts, full copies are used instead.
  - Up to 4 Versions are Stored at once (#352).
- **A Chunk records where each piece is:** `content.Chunk` gains its scheme and a list of `{account, ref}` places. A Chunk with neither is a whole Chunk on Telegram, as every Chunk recorded so far is, so nothing is rewritten.
- **A repair pass,** reconciled from the Index like the Mirror, does three jobs:
  - rebuilds pieces lost with an account onto other accounts;
  - spreads Versions that had to put 2 pieces on one account once room allows;
  - removes pieces no longer wanted.
  
  More shows each account's free room and state, and how many Versions are less protected than their scheme.

### Journal

- **Written to both Journal Accounts.** A record counts as written once both hold it. If either is unreachable, saves wait rather than let the two differ. Rebuilds read from either.
- **Every Journal Store:** this holds for the drive's Journal and each Compartment's.
- **Moving the Journal:** copy each Journal Store to both accounts, rebuild an Index from the copy and compare it with the running one, then switch. The old Telegram Journal channels are kept until the Owner deletes them.
  - **When (#360):** automatically, at the first Unlock where both Journal Accounts answer. A move that fails leaves the Journal where it was, to try again at the next Unlock; what was copied stays.
  - **The switch:** the move ends by appending one last record to the Telegram Journal, naming the two accounts. Every later Unlock reads it, even on an empty disk, and goes there. It is sealed under its own Context, so an older Gateway can't open it and refuses the Journal as altered rather than write where no one reads.
  - **Evening out:** each Unlock copies to each Journal Account any object only the other holds, such as a record a cut-short save left on one.
  - **Compartments' Journal Stores** move the same way (#361), below.
- **The Mirror is unchanged.** It still copies the drive's Journal Store and the Chunks of Mirrored Folders to R2. A Chunk is copied there whole, rebuilt from its data pieces.

### Compartments and Owners

- **Compartments use the accounts too,** reached while the drive is Unlocked, as today. Each has its own scheme setting, which can opt out of coding (One copy).
  - A Compartment's Journal Store is on the Journal Accounts, and its pieces on its Owner's accounts.
  - **As built (#361):** its sealed header gains `pieces`, a random name: its pieces are stored under it on every account, and its Journal Store, with "h" and "n", under `<pieces>.journal` on both Journal Accounts. A rebuild lists the Journal Accounts' Stores and opens the header of each `.journal` one. Its Content Store stays a Telegram channel, for overflow and the files stored before it moved; only new files are coded over the accounts.
  - **Existing Compartments move at Unlock,** as the drive's Journal does: Journal Store, header and name are copied and checked, then the Telegram header is replaced by one saying `moved`, and the Telegram Journal gets the last record naming the accounts. A rebuild skips Telegram headers saying `moved`; an account copy whose Telegram header doesn't say so is a move cut short, taken up again under the same name. Secure ones move once phrase C opens them.
  - **Handing:** one on the accounts can't be handed to a Keeper; a Compartment any of whose Stores was handed stays on Telegram.
  - A Shred deletes the Journal Store from both Journal Accounts first, then the Compartment's pieces everywhere.
  - The Keeper and channel hand-overs of [ADR-0010](./0010-sharing-is-a-compartment-the-guest-owns.md) are being removed by the multi-user design (#176, #182). Under #182's roles, Members get direct access only where the service can stop them deleting, so none on Google Drive.
- **Each Owner's accounts are their own.** Until the multi-user platform (#176–#184), the Operator's accounts are in `config.json`. With it (#177, #180), each Owner's list moves into that Owner's sealed state, added in the browser. The one sidecar serves every Unlocked Owner's remotes, named by Owner, each Owner behind an S3 key of their own.

## What this replaces

- [ADR-0001](./0001-telegram-is-the-source-of-truth.md)'s "Telegram is the source of truth" becomes "the Journal Accounts are the source of truth". The Index is still disposable.
- [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md)'s single Storage Backend becomes one per account. Its Store rules, names and sealing stand; a Chunk's location is now a scheme and its pieces' places.

## What this does not change

- Every service sees only sealed objects with random names, as Telegram does. A single piece of a coded Chunk is a slice of ciphertext.
- A Version's Data Key, Chunk sealing and Chunk size are as before.

## Considered Options

- **Two full copies per folder** (an earlier decision on #354): simpler, but 2× the space for surviving 1 lost account, where 4+2 survives 2 for 1.5×.
- **Coding whole files instead of Chunks**: larger pieces, but the whole file must be in hand before coding, and seeking needs bigger reads.
- **Each Chunk placed on its own set of accounts**: spreads one big file wider, but a 1 GB video would touch every account, so any 3 lost would damage it.
- **One fixed scheme**: less to test, but wider schemes such as 6+3 or 8+3 become worth it as accounts are added.
- **Telegram holding one piece of every coded Version**: unlimited room and 5 free accounts to start instead of 6, but Telegram's throttling would slow every save and every repair.
- **One Journal Account, with the Mirror as its backup**: simpler, but Compartment Journals would have one copy, and the files would outlive the map that opens them.
- **Journal Accounts holding only the Journal**: a cleaner separation, but two free accounts' room wasted. One piece of a coded Chunk reveals nothing on its own.
- **rclone linked into the Gateway**: one process and typed calls, but a very large dependency whose Go API isn't promised stable.
- **An adapter per service, written here**: no rclone, but new code for every service.
- **Credentials in rclone.conf on the VM**: simpler, but readable while Locked, which no other backend credential is.

## Consequences

- **Losing accounts:**
  - Losing any 2 accounts loses no coded Version, and the repair pass rebuilds their pieces elsewhere.
  - Losing 3 before repair finishes damages Versions with pieces on all 3. One-copy folders lose whatever was on a lost account.
  - Existing Chunks stay whole on Telegram, where they are, with one copy each; they are not recoded.
- **Traffic:**
  - The VM uploads 1.5× the bytes of a single copy.
  - Downloads need only the fastest data pieces, with parity as a fallback.
  - Coding turns one object into six, so request caps on free tiers matter. Small files are copied rather than coded for this reason.
- **Snapshots grow** with a place for every piece, about 6× per Chunk.
- **Terms of service:** pooling several free accounts of one service may break its terms, and an account it closes is a lost account.
- **rclone:** `serve s3` is marked Experimental, so the image is pinned and S3 behaviour is tested on each upgrade.
- **The VM runs one more container.** The drive can't Store anywhere but Telegram until the sidecar is up.

## Telegram as an account (#438)

Telegram, until then only the overflow, is an account with unlimited room: it takes the last parity piece of each coded Chunk and one copy of each small file, and is listed first in More. Reads fetch data pieces, so they stay off it. A scheme needs its pieces besides Telegram's over Parity accounts with room, rounded up, and is offered once those plus Telegram give each piece its own place. Protected room counts Telegram's room as unlimited. A piece on Telegram is as spread as one anywhere, so the repair pass no longer moves it; a Chunk kept only on Telegram for want of room is still recoded once there is room. Draining and removing Telegram come later: the drive's Journal until it has moved, files from before accounts, and Compartments handed to a Keeper live there.

## Old files move, and More says what is left (#445)

The repair pass codes Chunks kept whole on Telegram from before Storage Accounts onto the accounts by the scheme of where they are, about 1 GB a pass, the next pass a minute after one that moved some. It reads every new piece back before the Replace, so the Telegram copy goes only once they are sound. A "Moving to the accounts" block in More shows where the drive's Journal is, how many Compartments are on the accounts, and how many Versions have moved, and goes once everything is in place.

## A limit per account (#443)

The Owner can cap what Obsignet uses of an account. The drive's Journal records it as a `limit` Change (account, bytes; 0 takes it off), and the Index keeps the current limits in its snapshot. An account's room is the smaller of its own free space and its limit less what the last repair pass counted there, plus what was put since. At the limit it takes no new pieces; nothing moves off it.

## Which Google account each is (#452)

For each Google Drive account the Gateway asks Google which account it signs in as (Drive's `about`, allowed by `drive.file`): at sign-in, and at Unlock for any whose email isn't known yet, refreshing the sealed token if it has expired. The drive's Journal records it as an `account-email` Change, so a restore from the Recovery Phrase brings it back, and a note `obsignet-account.txt` in the account's Obsignet folder names the account ID and email, readable in Google Drive without Obsignet. More shows the email under each account's figures.

## A Compartment chooses its accounts (#424, part 1)

The Owner can limit a Compartment to some of the Storage Accounts from its ⋯ menu. Its own Journal records the choice as an `accounts` Change (none for every one), and its Index keeps it in the snapshot. New files go only to the chosen accounts, Telegram still taking its piece; the protection offered counts only them. The repair pass treats a piece on an account not chosen as it treats one on a draining account: it counts as less protected and moves onto a chosen one. Part 2 moves the Compartment's Journal onto the chosen accounts, with a pointer in the drive's Journal.

## A limit on Telegram (#451)

Telegram can have a limit as any account can, recorded the same way with account "". It counts everything Obsignet keeps there, files still to move off it included. At its limit Telegram takes nothing: no parity piece, no small-file copy, and no fallback copy, so new files go only to the other accounts, and wait in Staging if they are full too.

## A Compartment's Journal on its chosen accounts (#424, part 2)

A Compartment limited to some accounts keeps its Journal on two of them, those with the most room. With one account and Telegram chosen, it is on both, in a Store of its own on Telegram. With only one chosen, it is on that account alone (#646): the Owner's choice means nothing of the Compartment's Journal goes elsewhere, and losing that account loses the Journal with the files. Before, a second copy went to Telegram all the same; a Journal kept so moves to the account alone at the next Unlock. Where it is kept stays put while that still fits the choice. When the choice changes that, the Journal moves at once while Unlocked: it is copied, 16 objects at once, and checked while the Compartment is still written to, with no Snapshot taken meanwhile; then writes and renames are held off while the last few records follow (`journal.Journal.Move`, #612), the drive's Journal records where it now is (a `compartment-journal` Change naming the Journal Store, its accounts and any Telegram Store), and only then is the old copy deleted. Saving the choice doesn't wait for the move (#608): it runs in the background, apart from the request, and Moving now shows it. A move that gets no further for 5 minutes, as when an account refuses every write, is given up. A failure leaves it where it was, Moving now says why, and it is tried again after 5 minutes, backing off to an hour, when an account's state changes, and at each Unlock. Once the drive's Journal has the new home, the move counts as done whatever happens next (#610): the new copy is never deleted, and an old one that couldn't be reached is deleted at a later Unlock if it was on the Journal Accounts, and otherwise stays there unused. Each move uses a new Journal Store name, so the old copy's final record never lands in the new one. Unlock opens such a Compartment straight from the drive's pointer, and deletes any copy a move left behind. A Telegram Store is addressed by refs, not names, so `storage.ByName` makes it name-addressed to be a side of `storage.Both`.

## How many moves go at once (#613, #623, #639, #648, #650, #652)

The repair passes of the drive and every Compartment share two limits. **Memory:** 192 MiB, what the largest Chunk takes coded 4+2; a move that doesn't fit waits. Storing shares it (#648), below. Chunks under 1 MiB have 8 MiB of their own, and lanes of their own, so they never wait behind a large one (#652). **Pace:** how many moves may use each account at once, where a move counts against every account it reads from or writes to. There is no highest number but the memory. An account starts at 2 after each Unlock. About every 10 seconds, once it is full and the moves it is judged by are done, it is given 1 more if the last one made it at least 10% faster; if not, it goes back by 1 and tries again after 5 minutes. When it asks to slow down, or an upload or read on it times out, it halves at once, at least to 1, and isn't raised for 5 minutes. Timeouts count because rclone waits out Google's slow-downs itself, so the Gateway often sees nothing else (#639). A failed move counts as no bytes moved, so failures never look like speed. A move takes its memory before its accounts, and only asks for it once they have room, so one that waits for memory keeps nobody off an account and its wait isn't taken for a slow account (#652). Should they fill up meanwhile, it keeps the memory until one is free, or small moves could hold a large one back for long.

Storing new files takes its memory from the same 192 MiB, first come first served, since both at once could pass the container's 512 MB. It counts 16 MiB for each object over 16 MiB that it sends, which the S3 client buffers, so the largest Chunk coded 4+2 takes 96 MiB; an in-app copy also counts reading its source whole. Smaller objects read from Staging are sent unbuffered and never wait. Browser uploads go on meanwhile, since they only stream to Staging. Sending each object in one request, with no buffer, was considered: Storing would never wait for memory, but a failed send would start the whole object again, and in-app copies would still have no limit.

Within a move, a Chunk's pieces or copies are uploaded all at once (#650), which holds no more memory, as they are read from the Chunk's own bytes. Copies are then checked all at once too, and count once each, but pieces one at a time. Checking all six pieces of a 128 MiB Chunk at once was measured: the heap peaked at 518 MB instead of 262 MB, past the container's 512 MB, as they arrive faster than the Chunk's own bytes are collected.

One number for all accounts was considered: simpler, but every slow-down of one account would hold back moves between the others. For the same reason a pass works Chunks in lanes, by the accounts they are read from, so a move that waits for one account doesn't stop those behind it that don't use it.

## Telegram accounts (#544, part 1)

Telegram has no rclone backend, so a Telegram account (type `telegram`) runs outside the sidecar: `accounts.Router` starts each account on the sidecar for its type, Telegram's being `storage/telegram`'s, and every other one on rclone, so the rest of the Gateway sees one Pool. Each Telegram account is its own login, with its own gotd client, FLOOD_WAIT waits and session. The session is the `session` secret in the account's sealed file, as a Google token is, held in memory while Unlocked and sealed again at each refresh and at Lock. Each Store is a private channel titled `<account ID>/<Store name>`, so two accounts on one login couldn't share a channel by title. A Telegram account counts as unlimited room, and keeps no account note. Its proxy is a `telegram` section of the config's `sidecar`, beside `rclone`'s, so that section may now hold more than one.

## Adding a Telegram account in the browser (#544, part 2)

More → Add account → Telegram asks for the account ID and phone number, then the code Telegram sends, then the two-step password if the login has one. `POST /accounts` with `type` `telegram` starts the sign-in: `storage/telegram` connects a client holding its session in memory and has Telegram send the code, and the Gateway answers a token naming the sign-in, which lasts 10 minutes. `POST /accounts/{token}/code` and `/password` take the next steps; a wrong code or password answers 422 (`ErrAccountLogin`) and may be typed again, an expired or unknown token 400. Once signed in, the login is refused with 409 (`ErrSameLogin`) if a listed Telegram account, or today's Telegram, already signs in as the same Telegram user, naming it, since two accounts on one login would share its channels. Otherwise the session is sealed as the account's `session` secret, the account is added, never as a Journal Account, and the drive's Journal records an `account-login` Change with the Telegram user ID and the login shown: *@username*, or the phone without one. More shows that login under the account's figures, and today's Telegram's too, which its connection now reports with its user ID.

## Notes (#418)

- **A failing account damages nothing.** When Cleanup checks whether a Chunk can still be read, an object on an account that couldn't be listed isn't counted lost, so a failing account doesn't mark Versions Damaged.
- **Rebuilding reads whole pieces into memory.** A read that has to decode holds a Chunk's data pieces whole (128 MB's worth) in memory. That is accepted while losing an account is rare and the repair pass (#362) soon moves its pieces.
- **A short read records no hash.** A Chunk's SHA-256 is recorded only when the store read every byte of it, since a store that read less can't vouch for the rest.
- **A repair pass records what it put, even when it stops early.** Its Replace Changes are recorded in batches (#479), and the last batch is recorded even when the pass is cancelled or fails, so pieces already put are not left unreferenced. If a batch can't be recorded whole, say because a file went meanwhile, each Change is recorded alone, and the pieces put for any that fails are deleted. Whatever a failed delete leaves, Cleanup removes once it is a day old.
- **Account IDs follow S3's bucket-name rules,** since each names its bucket on the sidecar's S3 server: 3 to 63 lower-case letters, digits and hyphens, starting and ending with a letter or digit.
- **Account remotes are named `acct-<id>`,** so none can clash with the `combine` remote, `pool`.
- **The S3 key ID is 20 characters,** like AWS's, because rclone's S3 server rejects very short ones.
- **Secrets go to rclone plain.** `config/create` is called with `obscure`, so rclone obscures them as its config needs, and with `nonInteractive`, so it asks nothing back.
- **The accounts added in the browser are sealed under keys of their own.** Their list's backend keys are derived with the name `accounts-added`, which no account's can be, since those are all `account/<id>`, so no account's keys open the list.
- **Google sign-in asks for consent every time** (`prompt=consent`, with `access_type=offline`), because Google only gives a refresh token when consent is asked for, and the Gateway needs one to keep the account working after the access token expires.

## Choosing the drive's Journal Accounts (#554)

The Owner chooses in the app which accounts keep the drive's Journal: two or more, Telegram among them if they like, not one that is draining or the archive. Until they first choose, it is the pair `config.json` or being added first makes (#360). Every save waits for all of them (`storage.Copies`).

- **Marking one** copies the Journal to it in the background, with the move of #612: the drive stays writable, and only once the copy rebuilds the same Index does it join and do saves wait for it. A copy that fails says why in Moving now and is tried again.
- **Unmarking one** needs two others that hold the Journal. Saves stop waiting for it at once, one under way too, so an account that no longer answers can be replaced. Its copy is deleted, later if it can't be reached now.
- **The choice is kept twice:** sealed in `data_dir/journal-accounts`, which goes before `config.json`, and as a sealed note in every account's `activity` Store, Telegram's in the old Journal Store. Each change raises its serial, and the highest counts. A Gateway with an empty disk reads the notes, so it finds the Journal without the Gateway that was lost.
- **An account that hasn't started** no longer keeps the drive from opening, as long as another one that keeps the Journal has: what it lacks is staged on the Gateway's disk (ADR-0018) or on the others. When the choice came from the notes, that disk is gone, so all must have started.
- **Telegram's copy** goes in a Store of its own (`store-name/journal-copy`). The Journal Store there stays ended by the record that says the Journal left it.
- **Compartments** that use every account keep their Journals where they are. A new one's goes to the two of the chosen accounts with the most room, or to the only one and Telegram, and the drive's Journal records where. An account can't be removed while it keeps the drive's Journal or a Compartment's.
- **A restore from the Mirror** puts the drive's Journal on the chosen accounts.
