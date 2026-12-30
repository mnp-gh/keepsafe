# File contents spread over several storage accounts through an rclone sidecar; the Journal has an account of its own

The drive can now use many **Storage Accounts** at once: Google Drive accounts, S3-style buckets (Oracle Object Storage, Cloudflare R2, Backblaze B2, IDrive e2…) and any other service rclone supports. Adding room is adding an account. One account is the **Journal Account**: it holds the Journal Stores and nothing else. The rest are **Content Accounts**, which hold Chunks. Today's Telegram account stays as a Content Account for everything already there, and takes new files only when the others are full or failing. The Gateway reaches every account except Telegram through **rclone**, run as a sidecar container. Keepsafe keeps its own Journal, placement and copies; rclone only puts, gets, lists and deletes objects, and reports each account's free room (#354).

We chose this so that adding room needs only a new account, not new code. Keeping the Journal apart from the files means no single account holds both the map of the drive and its contents.

## Rules

- **Accounts** are listed in `config.json` under `"accounts"` (per Owner later; see below). Each entry has a short ID the Owner chooses, never reused; a role, `journal` or `content`; an rclone backend type; and its non-secret options, such as bucket, region or endpoint. Exactly one account is the Journal Account; each install chooses which service that is (Google Drive here).
- **Credentials** are held by the Gateway alone. Each account's secrets are entered with `keepsafe login <account>`: an access key, or for Google Drive the token from `rclone authorize "drive"` run on any computer with a browser. They are sealed under HKDF(Master Key, `keepsafe/v1/backend/account/<id>`). One OAuth client serves any number of Google accounts, each with its own token.
- **The sidecar** is `rclone rcd`, pinned by image digest, in the same compose project as the Gateway, on an internal network the two share with nothing else. It runs with no config file. Its rc API needs a password from the compose `.env`, readable by the VM user only. At Unlock the Gateway:
  1. creates each account's remote in rclone's memory with `config/create`;
  2. creates a `combine` remote with one directory per account;
  3. serves it with `serve/start type=s3`, under an S3 key the Gateway makes fresh at each Unlock.
  
  At Lock it stops the server and deletes the remotes. After a restart rclone holds nothing until the Owner Unlocks, as the Gateway holds nothing. rclone refreshes OAuth access tokens in memory; the Gateway reads them back with `config/get` and seals them again.
- **The Gateway speaks S3 to the sidecar.** An account is a bucket; a Store is a key prefix (its derived name, as for the Mirror in [ADR-0011](./0011-the-mirror-is-reconciled-from-the-drive.md)); a ref is the object's key. Telegram keeps its own adapter.
- **A Chunk names its account.** `content.Chunk` gains `account`, empty for Telegram, so every Chunk already recorded stays valid as it is. Copies, when a folder asks for two, are further `{account, ref}` places on the same Chunk, each on a different account.
- **Placement is per Version.** A new Version's Chunks all go to one Content Account. It is the account with the most free room that has room for the whole Version, leaving out accounts that are full or failing. Reading a file then needs one account, and losing an account loses whole files, never parts of one.
  - Free room is the account's `operations/about` free space, read at Unlock and every few minutes, less what the Gateway has started storing there since.
  - Telegram has no limit, so it is chosen only when no other account fits.
  - Up to 4 Versions are Stored at once (#352), so several accounts fill in parallel.
- **Copies are chosen per folder.** The drive default is one; a folder's ⋯ menu sets one or two, and subfolders follow unless set themselves. The setting is a Journal Change. A background pass, reconciled like the Mirror, adds a missing second copy on another account and removes copies no longer wanted.
- **The Journal Account holds every Journal Store:** the drive's and each Compartment's. Moving the Journal there is one step: copy each Journal Store, rebuild the Index from the copy and compare it with the running one, then switch `config.json`. The old Telegram Journal channels are kept until the Owner deletes them.
- **Compartments use the accounts too,** reached while the drive is Unlocked, as today. A Compartment's Journal Store is on its Owner's Journal Account, and its Chunks spread over its Owner's Content Accounts like the drive's. The Keeper and channel hand-overs of [ADR-0010](./0010-sharing-is-a-compartment-the-guest-owns.md) are being removed by the multi-user design (#176, #182), so no Compartment needs to stay on Telegram for one. Under #182's roles, a Member gets direct access to an account only where the service can stop them deleting. Google Drive editors can always delete, so Members reach Compartments on Drive through the Gateway while the Owner or an Admin is Unlocked. A Shred deletes the Journal Store first, then the Compartment's Chunks on every account.
- **Each Owner's accounts are their own.** Until the multi-user platform (#176–#184), the Operator's accounts are in `config.json`. With it (#177, #180), each Owner's account list moves into that Owner's sealed state, added from the browser. The one sidecar serves every Unlocked Owner's remotes, named by Owner, each Owner behind an S3 key of their own.
- **The Mirror is unchanged:** it still copies the drive's Journal Store and Mirrored Folders to R2. It is the recovery path if the Journal Account is lost.

## What this replaces

- [ADR-0001](./0001-telegram-is-the-source-of-truth.md)'s "Telegram is the source of truth" becomes "the Journal Account is the source of truth"; the Index is still disposable.
- [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md)'s single Storage Backend becomes one per account. Its Store rules, names and sealing stand; a Chunk's location is now its account plus ref.

## What this does not change

- Every service sees only sealed objects with random names, as Telegram does.
- Chunks stay at most 128 MB, and a Version's Data Key and Chunks are sealed as before; moving a Chunk between accounts copies sealed bytes.

## Considered Options

- **rclone linked into the Gateway**: one process and typed calls, but a very large dependency whose Go API isn't promised stable.
- **An adapter per service, written here**: no rclone, but new code for every service.
- **Credentials in rclone.conf on the VM**: simplest, but readable while Locked, which no other backend credential is.
- **The Journal copied to every account**: any surviving account could rebuild the drive, but every account would then hold the whole map.
- **Each Chunk placed on its own account**: faster for one big video, but losing any account would damage files spread over it.
- **Telegram as an equal account**: it has no limit, so "most free room" would always pick it.

## Consequences

- Losing a Content Account damages the Versions with their only copy there. Folders set to two copies survive it, and Mirrored Folders can be restored from R2.
- Losing the Journal Account loses the map until a restore from the Mirror. Compartments are never Mirrored, so they are lost with it.
- Pooling several free accounts of one service may break that service's terms, and an account it closes is a lost account.
- `serve s3` is marked Experimental in rclone, which is one reason the image is pinned. It also means S3 behaviour must be tested on each rclone upgrade.
- The VM runs one more container. The drive can't Store anywhere but Telegram until the sidecar is up.
