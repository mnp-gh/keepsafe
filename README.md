# Obsignet

Called Keepsafe until #185. Stored formats keep that name in their labels (`keepsafe/v1/...`), so existing drives open unchanged.

A personal, iCloud-Drive-like file drive whose bytes live, encrypted, in a Storage Backend (a dedicated Telegram account in v1, swappable later) and fronted by a single Go service (the **Gateway**, built on [gotd](https://github.com/gotd/td)) reached through a Cloudflare Tunnel.

Status: M5 (Deploy + mirror) in progress. See the [milestones](https://github.com/mnp-gh/obsignet/milestones) for the v1 plan.

## Read first

- [`GLOSSARY.md`](./GLOSSARY.md): the project's vocabulary. Code and docs use these terms.
- [`docs/adr/`](./docs/adr/): why the big decisions went the way they did.
  - [0001](./docs/adr/0001-telegram-is-the-source-of-truth.md) Telegram is the source of truth; the Index is disposable
  - [0002](./docs/adr/0002-gateway-encrypts-not-devices.md) The Gateway encrypts, not the Devices
  - [0003](./docs/adr/0003-tailscale-not-cloudflare-for-device-access.md) Devices reach the Gateway over Tailscale, not Cloudflare Tunnel (superseded by 0006)
  - [0004](./docs/adr/0004-symmetric-only-double-layer-format.md) Stored data uses symmetric, two-layer encryption only
  - [0005](./docs/adr/0005-telegram-session-sealed-under-master-key.md) The Telegram session is sealed under the Master Key, so a Locked Gateway is offline
  - [0006](./docs/adr/0006-cloudflare-tunnel-with-browser-wrapped-upload-keys.md) Devices reach the Gateway over Cloudflare Tunnel, with browser-wrapped upload keys
  - [0007](./docs/adr/0007-journal-layout-in-telegram.md) The Journal is a trimmed hash chain in a channel found by a derived title
  - [0008](./docs/adr/0008-unlock-through-cloudflare-with-an-unlock-key.md) The Owner Unlocks through Cloudflare, wrapping the Recovery Phrase to an on-disk Unlock Key
  - [0009](./docs/adr/0009-storage-backend-is-a-neutral-object-store.md) The Storage Backend is a neutral object store; the Journal orders by object name
- [`docs/keys.md`](./docs/keys.md): every key and secret, where it lives and what a leak or loss means.
- `docs/setup.md`: how to deploy and bring up the Gateway (written in M2).

## Run it locally

You need Docker and a dedicated Telegram account for the drive (never your personal one). No Cloudflare account is needed: the `local` login treats everyone who opens `http://localhost:8080` on this machine as the Owner.

1. Get an `api_id` and `api_hash` for the Telegram account at <https://my.telegram.org>, and put them in `deploy/.env`:

   ```sh
   TELEGRAM_API_ID=...
   TELEGRAM_API_HASH=...
   ```

2. In [`deploy/config.local.json`](./deploy/config.local.json), set `auth.owner` to your email.
3. Create the drive, write down the two 24-word Recovery Phrases it prints (A and B), then log in the Telegram account:

   ```sh
   docker compose -f deploy/compose.local.yml run --rm --build obsignet init /config.json
   docker compose -f deploy/compose.local.yml run --rm obsignet login /config.json
   ```

4. Start it, open <http://localhost:8080> and Unlock with both Recovery Phrases:

   ```sh
   docker compose -f deploy/compose.local.yml up -d
   ```

The example config connects to Telegram directly (`insecure_direct`), so Telegram sees your IP address. To use a SOCKS5 proxy instead, replace it with `"proxy": "host.docker.internal:1080"`. Guests need Cloudflare Access, so sharing Compartments doesn't work locally. To run it for real, see [`docs/setup.md`](./docs/setup.md).

## v1 in one paragraph

One Owner, who can share Compartments with Guests ([ADR-0010](docs/adr/0010-sharing-is-a-compartment-the-guest-owns.md)). A web app (works on Android, Mac and iPhone browsers) talks to the Gateway through a Cloudflare Tunnel, encrypting uploads in the browser. Saves are Staged on the Gateway and Stored to Telegram in the background as 128 MB-max encrypted Chunks, with every change recorded in an encrypted Journal so the whole drive can be rebuilt from Telegram plus the Owner's two 24-word Recovery Phrases. Versions and Trash are kept for 30 days, concurrent edits produce Conflict Copies, and Mirrored Folders are also copied to a Cloudflare R2 bucket ([ADR-0011](docs/adr/0011-the-mirror-is-reconciled-from-the-drive.md)). Native Mac and iOS File Provider apps are phase 2.

## Licence

MIT; see [LICENSE](LICENSE).
