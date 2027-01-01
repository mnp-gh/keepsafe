# Similar apps

Tools that overlap with Obsignet, what each does, and where Obsignet differs. This is reference material, not a decision record: the decisions are in [`adr/`](./adr/). Details were checked on 2027-01-01 and will go stale; correct them when they do.

No app found does everything Obsignet does together. That is a web drive behind Cloudflare, a Gateway that encrypts under two independent roots ([ADR-0016](./adr/0016-two-independent-roots-one-per-cipher-layer.md)), Chunks erasure-coded over free Storage Accounts ([ADR-0017](./adr/0017-file-contents-are-erasure-coded-over-storage-accounts.md)), a Journal that rebuilds the Index ([ADR-0001](./adr/0001-telegram-is-the-source-of-truth.md)) and sharing through Compartments ([ADR-0010](./adr/0010-sharing-is-a-compartment-the-guest-owns.md)). Teldrive is the closest in shape, and Tahoe-LAFS is the closest in design.

## At a glance

| App | Where bytes live | Who encrypts | Erasure coding | Sharing | Self-hosted | License |
| --- | --- | --- | --- | --- | --- | --- |
| **Obsignet** | Telegram + Storage Accounts (Drive, S3-style, Koofr…) | Gateway, two layers (three for secure Compartments) | Yes, across accounts | Compartments | Yes | Private |
| Teldrive | Telegram | Server, optional | No | Links | Yes | MIT |
| Cryptomator | Any synced folder or cloud | Client | No | No | Client only | GPLv3 |
| rclone crypt + union | Any rclone remote | Client | No | No | Client only | MIT |
| Tahoe-LAFS | Storage servers you run or trust | Client | Yes (default 3-of-10) | Capabilities | Yes | GPLv2+ or TGPPL |
| Storj | Decentralised node network | Client | Yes | Links | No (hosted network) | AGPLv3 (core) |
| Proton Drive | Proton | Client (E2E) | No | Links, users | No | Open-source clients |
| Filen | Filen | Client (E2E) | No | Links, users | No | AGPLv3 clients |
| Ente | Ente, or self-hosted | Client (E2E) | No (keeps replicas) | Albums, links | Optional | AGPLv3 |
| Tresorit | Tresorit | Client (E2E) | No | Links, users | No | Proprietary |
| Nextcloud / Seafile | Your server | Server (optional add-on), or client-side E2E folders | No | Users, links | Yes | AGPLv3 (both servers) |
| restic / Kopia / Borg | Any backend (S3, B2, SFTP…) | Client | No | No | Client only | BSD-2 / Apache-2.0 / BSD-3 |

## Telegram as storage

- **Teldrive** ([tgdrive/teldrive](https://github.com/tgdrive/teldrive)): a Go server with a web UI that stores files in Telegram channels and keeps the file tree in Postgres. Its optional `encrypt_files` setting encrypts uploads on the server using rclone's crypt format, with a random salt per part. Unlike Obsignet, its database is the source of truth rather than a cache, it has one backend with no erasure coding, and it uses one cipher under one key. Worth borrowing: its rclone backend, which lets rclone mount the drive.
- **Telegram mount and WebDAV tools** (TGFS, tgdrive forks, "Telegram Drive" clients): smaller projects that expose Telegram as a file system. Some encrypt on the client. Mostly single-user and without a journal.

## Encryption over storage you already have

- **Cryptomator**: encrypts each file on the client into a vault inside any synced folder. Names use AES-SIV and contents use AES-GCM, and the core libraries were audited by Cure53. It has no server, no sharing and no redundancy across providers, and everything rests on one password. Its per-file vault format is what Obsignet's Chunks replace with a Journal.
- **rclone crypt + union/chunker**: the do-it-yourself way to pool accounts and encrypt them. It has no web UI, no version history and no Journal, and a union remote only picks where each file goes, with no parity to survive losing an account.

## Spreading data across providers

- **Tahoe-LAFS**: encrypts on the client, then erasure-codes the result (zfec, k-of-n) across storage servers, so any k servers can rebuild a file. This is the same idea as ADR-0017's coding across accounts. Differences: its servers run Tahoe software, while Obsignet's Storage Accounts are ordinary cloud accounts reached through rclone; and it shares through capability strings, while Obsignet shares through Compartments.
- **Storj / Sia**: erasure-coded, client-encrypted storage on paid decentralised networks. They're a possible future Storage Account type rather than a competitor.
- **MultCloud / odrive**: combine many cloud accounts into one view, with no encryption and no parity.

## Hosted end-to-end encrypted drives

- **Proton Drive, Filen, Ente, Tresorit, Sync.com, MEGA, Internxt**: polished drives where the device encrypts, so the provider can't read files. Obsignet's Gateway encrypts instead ([ADR-0002](./adr/0002-gateway-encrypts-not-devices.md)), so whoever controls the VM while it is Unlocked can read files. The P9 end-to-end encryption milestone moves Obsignet toward this group. What these drives can't do: keep data on free third-party accounts or survive losing their one provider.
- **Ente** is the one that can also be self-hosted. It stores replicas in several object stores, where Obsignet erasure-codes.

## Self-hosted drives

- **Nextcloud, Seafile**: full self-hosted drives with sync clients. By default the server sees file contents. Both offer encryption options (Nextcloud's server-side and E2E modules, Seafile's encrypted libraries), but the data lives on one server or bucket with no coding across providers.

## Encrypted backup tools

- **restic, Kopia, Borg, Arq, Duplicati**: encrypted, deduplicated, content-addressed backups to S3, B2 and similar. Their snapshots and chunks look much like Obsignet's Journal Snapshots and Chunks, and Obsignet's keyed dedup hash serves the same purpose. They're backup tools, not a live drive with a browser UI and sharing.
