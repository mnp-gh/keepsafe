# Setup

How to bring up a Obsignet Gateway, in order:

1. [Build the image](#container-image)
2. Write the [configuration](#configuration)
3. Set up [Cloudflare](#cloudflare)
4. [Create the drive](#first-run-create-the-drive) and write down the Recovery Phrases
5. Log in the [Storage Account](#storage-account-login)
6. [Run](#running) the Gateway, then [Unlock](#unlock-and-lock) it

Every key and secret involved is listed in [`keys.md`](./keys.md).

On the home lab, the [Home lab](#home-lab) section does steps 1, 4, 5 and 6 with Docker Compose.

## Container image

The Gateway ships as a static Linux ARM64 binary on a distroless base, running as a non-root user. Its only volume is `/data`.

CI publishes it to `ghcr.io/mnp-gh/obsignet` after every merge to main that passes the checks, tagged `:main` and with the commit SHA (pin a SHA to roll back). The first time, make the package public under the repo's Packages settings so hosts pull without logging in. To build it yourself instead:

```sh
docker buildx build --platform linux/arm64 -t obsignet .
docker volume create obsignet-data
```

Put `config.json` in the volume with `"data_dir": "/data"`. The one-time commands run in the same image:

```sh
docker run -it --rm -v obsignet-data:/data obsignet init /data/config.json
docker run -it --rm -v obsignet-data:/data -e TELEGRAM_API_ID -e TELEGRAM_API_HASH obsignet login /data/config.json
```

Make sure the container's `RLIMIT_MEMLOCK` allows at least two memory pages (see [Memory hardening limits](#memory-hardening-limits)), and that `storage.telegram.proxy` is an address the container can reach (inside the container `127.0.0.1` is the container itself).

## Configuration

The Gateway reads one JSON file:

```json
{
  "data_dir": "/data",
  "auth": {
    "owner": "you@example.com",
    "cloudflare": {
      "team_domain": "yourteam.cloudflareaccess.com",
      "audience": "<the Access application's AUD tag>"
    }
  },
  "storage": {
    "telegram": {
      "proxy": "127.0.0.1:1080"
    }
  },
  "listen": "0.0.0.0:8080"
}
```

| Field | Meaning |
|---|---|
| `data_dir` | The Gateway's only volume. Created with mode 700; the Gateway refuses to start if other users can access it. |
| `auth.owner` | The one email allowed to call the Gateway, as the identity provider reports it. |
| `auth.<provider>` | Exactly one identity provider's section, named after it. Today that is `cloudflare` (see [Cloudflare](#cloudflare)), or `local` (`"local": {}`) for a Gateway on your own machine: every request whose Host is `localhost`, `127.0.0.1` or `[::1]` is the Owner, so publish its port on `127.0.0.1` only (see [Run it locally](../README.md#run-it-locally)). Another provider is a new adapter in `internal/auth/` plus a line in `main.go`. |
| `auth.cloudflare.team_domain` | Your Access team domain, which signs the tokens the Gateway verifies. |
| `auth.cloudflare.audience` | The Access application's audience (AUD) tag. Tokens for any other application are refused. |
| `listen` | Where the Gateway serves plain HTTP for `cloudflared`. Defaults to `127.0.0.1:8080`. In a container use `0.0.0.0:8080` and publish the port to no one: put only `cloudflared` on the same Docker network. |
| `storage.<backend>` | Optional: at most one Storage Backend's section, named after it. Today that is `telegram`; another backend is a new adapter in `internal/storage/` plus a line in `main.go` (ADR-0009). Without it the drive runs on the Storage Accounts alone (#545): list two accounts with `"journal": true` under `accounts`, skip `obsignet login`, and add Telegram accounts later in More. |
| `mirror.r2.account_id`, `mirror.r2.bucket` | Optional. The Cloudflare account and R2 bucket holding the Mirror (ADR-0011). Its access key is not here: `obsignet login mirror` asks for it and seals it. |
| `storage.telegram.proxy` | SOCKS5 address all Telegram traffic goes through. Required: the Gateway won't start without it. |
| `staging_cap_gb` | Optional. The most disk Staging may use, in GB, for saved files not yet Stored. Past it, new saves are refused (507) until the Gateway catches up. Defaults to `50`. Staged files live in `data_dir/staging`, sealed, and each Compartment's in `data_dir/compartments/<id>/staging`, each with this cap. |
| `cache_gb` | Optional. The most disk the read cache may use, in GB, for Chunks as downloaded (still sealed). Past it, the least recently read Chunk is evicted. Defaults to `20`. It lives in `data_dir/cache`, survives restarts, and can be deleted at any time while the Gateway is stopped. |
| `storage.telegram.insecure_direct` | `true` allows starting without a `proxy`, for local development only. |

## Cloudflare

Devices reach the Gateway through a Cloudflare Tunnel, behind Cloudflare Access (ADR-0006). The tunnel's token belongs to the `cloudflared` container, not the Gateway.

One-time, in the Cloudflare Zero Trust dashboard:

1. Create a **Tunnel** and a public hostname that points at `http://<gateway>:8080`. Run `cloudflared` on the same private Docker network as the Gateway, with the tunnel token in its environment.
2. Create a **self-hosted Access application** for that hostname, with one policy that allows your email and your Guests' emails (ADR-0010). The policy is the real gate: while Locked, the Gateway can't read the Guest lists, so it shows anyone the policy lets in that Obsignet is locked.
3. Copy the application's **AUD tag** into `auth.cloudflare.audience`, and your team domain (Settings, Custom Pages) into `auth.cloudflare.team_domain`.
4. Turn on **HSTS** for the hostname (SSL/TLS, Edge Certificates: max-age 12 months, include subdomains). The Gateway doesn't send it itself (#205).

Access is not the only check. The Gateway verifies the `Cf-Access-Jwt-Assertion` token on every request: its signature against your team's keys (fetched from `https://<team domain>/cdn-cgi/access/certs` and cached), its audience and its expiry. Anything else gets `403` before any other handler runs, including a request that reaches the Gateway's port without going through Cloudflare, or one that only sets an identity header. Only the email equal to `auth.owner` reaches the drive. A Guest of a Compartment reaches only sessions, the Compartment list and the Files API under `/compartments/{id}/` for their own Compartments, and anyone else only the app, `/status` and `/identity`.

Access authenticates with a cookie, so every request other than `GET`, `HEAD` and `OPTIONS` must also send a CSRF token. `GET /csrf-token` returns it; send it back in the `X-CSRF-Token` header. The token is tied to your login (its email and when its Access session ends) and is not an encryption key.

## Secrets

Secrets never go in the config file. They are passed as environment variables, as each is introduced (see [`keys.md`](./keys.md)).

## First run: create the drive

```sh
obsignet init /path/to/config.json
```

Prints two 24-word **Recovery Phrases**, A and B, once (ADR-0016). Write both on paper and keep them in more than one safe place: they are the only copy, and losing either one loses the drive. On disk it leaves two small sealed key checks (`key-check-a`, `key-check-b`), so a wrong phrase can be rejected at Unlock and named, and the **Unlock Key** (`data_dir/unlock-key`, ADR-0008), which lets a browser send the phrase to a Locked Gateway without Cloudflare reading it. Running it again refuses.

It also prints two **fingerprints**: the Unlock Key's, and the transport key's (ADR-0006). Note both down: when a browser connects for the first time, check that it shows the same values; it then pins them, and a changed fingerprint is a hard error. `obsignet fingerprint /path/to/config.json` (or `docker exec obsignet /obsignet fingerprint /data/config.json`) shows them again: the Unlock Key's always, the transport key's only while the Gateway is Unlocked, since it is derived from the Master Key and never changes.

If you suspect someone has copied `data_dir`, replace the Unlock Key with `obsignet unlock-key rotate /path/to/config.json`. It prints the new fingerprint; the running Gateway uses the new key at once, and every browser must re-pin it before it can Unlock again: the web app refuses the changed key until that site's data is cleared in the browser, after which it shows the new fingerprint to confirm.

## Running

```sh
docker run -d --name obsignet --restart unless-stopped -v obsignet-data:/data \
  -e TELEGRAM_API_ID -e TELEGRAM_API_HASH obsignet
```

(or `obsignet serve /path/to/config.json` without Docker).

The Gateway starts **Locked**. From a Device signed in through Access, `GET https://<your hostname>/status` reports `{"state":"locked"}`, and every other path returns `423`.

## Storage Account login

Create a dedicated Telegram account for the drive (never your personal one) and get an `api_id` and `api_hash` for it at <https://my.telegram.org>. Set them as environment variables for both `login` and `serve`:

```sh
export TELEGRAM_API_ID=... TELEGRAM_API_HASH=...
obsignet login /path/to/config.json
```

It asks for the Recovery Phrases (hidden, A then B), then the Storage Account's phone number, the code Telegram sends, and the 2FA password if set. Only Telegram's session is kept, sealed under keys derived from the Master Keys (ADR-0005); the phone, code and password are not stored. Run it once, with `storage.telegram.proxy` configured.

With a `mirror` section, also run `obsignet login mirror /path/to/config.json`. It asks for the Recovery Phrases and an R2 access key (create one in the Cloudflare dashboard with Object Read & Write on the one bucket), checks it reaches the bucket, and keeps it sealed in `data_dir/r2-access-key` under the `r2` backend key.

Once the Index is ready, the Gateway keeps the Mirror in step (ADR-0011): at once, after every change, and every 5 minutes. It copies the Journal, its Snapshots and the Chunks of every Version under a Mirrored Folder (Trash and older Versions too), reading them through the read cache, and deletes from the bucket what the drive no longer keeps. A Chunk stored since #228 records its SHA-256. Its Mirror copy carries the hash as object metadata, and each pass checks it with one HEAD request per Chunk, copying again any that differ. A Chunk whose bytes on the Storage Backend don't match is reported, not copied. `GET /status` shows it as `"mirror"`: `"off"` with no `mirror` section, `"connecting"`, `"up to date"`, `"N behind"` while copying or after a failed pass (with the error, which the log repeats; it is retried every 5 minutes), or `"disconnected"` while Locked. A Chunk missing from the Storage Backend stays behind for good, like the damaged Version it belongs to. If the Mirror's Journal is ahead of the drive's, as after Unlocking on a new Storage Account, it shows an error and the Gateway leaves the Mirror untouched: run `obsignet restore` first.

All Telegram traffic goes through the SOCKS5 `proxy`. Without one the Gateway refuses to start, unless `insecure_direct` is set for local development.

After Unlock the Gateway connects to Telegram, and `GET /status` shows `"storage":"connected as <username>"` (`"removed"` for a drive without Telegram, #545). If login hasn't been done it shows an error telling you to run `obsignet login`. Lock disconnects, so a Locked Gateway has no Telegram connection at all.

Once connected, the Gateway rebuilds the Index from the Storage Backend (ADR-0001, ADR-0007, ADR-0009). On the first Unlock it creates the drive's two Stores, the Content Store and the Journal Store (in Telegram, two private channels); their names look random and are derived from Recovery Phrase A, so don't rename them. `/status` shows `"index":"rebuilding"`, then `"ready"`. `"ready, N damaged Versions"` means Chunks are missing from the Storage Backend (the Gateway log names the Versions; nothing is deleted for them). An `"error: ..."` about a missing, reordered or altered Journal Record means the Journal Store was tampered with, and the Gateway refuses to trust any of it. After each rebuild, Chunks that no Journal Record refers to and that are more than a day old (left by an interrupted upload) are deleted.

## Storage Accounts

Storage Accounts (ADR-0017) are services such as Google Drive or a B2 bucket, reached through the rclone sidecar. List them under `accounts` in `config.json`:

```json
"accounts": [
  {"id": "gdrive-main", "type": "drive", "options": {"scope": "drive.file", "client_id": "…"}, "secrets": ["client_secret", "token"], "journal": true},
  {"id": "b2-free", "type": "b2", "secrets": ["account", "key"], "journal": true, "size_gb": 10}
]
```

- **`id`** names the account for good: it is recorded with every piece stored there, so never change or reuse one. Use 3 to 63 lowercase letters, digits and hyphens.
- **`type` and `options`** are rclone's backend name and its options that aren't secret, as `rclone config create` takes them.
- **`secrets`** names the backend's secret options. They never go in `config.json`.
- **`journal`** marks the two accounts that hold the Journal. Mark exactly two, on different services. They hold file pieces too, and about 1 GB is kept free on each.

New files are coded 4+2 until you choose otherwise: **More → Storage Accounts → Change protection** offers 4+1 and 3+2 from 5 accounts with room, and 6+2, 6+3 and 8+3 from 8, 9 and 11, and each Compartment has its own **Protection** in its ⋯ menu, where One copy is offered too. To retire an account, mark it `"draining": true` in `config.json` and restart: it takes no new pieces, and the repair pass moves what it holds to the others while it still answers. More shows how much is left, then "empty". Then **More → Storage Accounts → Remove an account** stops Obsignet using it for good; nothing on it is deleted, so close the account yourself. Removing one that isn't empty rebuilds what it held from the other accounts' pieces, and loses files kept as one copy there. Every account also gets a tiny object written and deleted at each Unlock and weekly, so services that close idle accounts see it used.

A repair pass runs a minute after Unlock, then daily and after an account's state changes. It rebuilds what a lost account held, spreads pieces once more accounts have room, and codes files kept on Telegram or as copies for want of room; More → Storage Accounts → **Repair** says how many Versions are still less protected than chosen. An account that stops answering is waited for; one removed from `config.json` counts as lost.

A folder's ⋯ menu has **Keep one copy of new files**, which its subfolders follow unless they choose otherwise. Files already stored keep theirs. `PUT /settings` takes `{"scheme": {"data": 6, "parity": 3}}`; `POST /settings` answers the current `scheme` and the `offered` ones.

At the first Unlock where both Journal Accounts answer, the Gateway moves the drive's Journal there from Telegram (#360). `/status` shows `"building":{"step":"moving",…}` with the objects copied. Once it has checked that the copy rebuilds the same Index, it appends a last record to the Telegram Journal channel naming the two accounts, and from then on writes only to them; the channel is kept until you delete it. A save counts once both accounts hold it: while one can't be reached, saves wait. Compartments follow (#361): new ones keep their Journal on both Journal Accounts and their new files coded over the accounts, and existing ones move at Unlock, except any handed over before Keepers were removed (#485), which stay on Telegram. The Mirror copies the Journal from the Journal Accounts. If the move fails, the log says why (`Journal: not moved to the Journal Accounts yet: …`) and the next Unlock tries again. Once moved, a Gateway whose config lacks either account refuses to open the drive, and an older image refuses the Journal as altered: don't roll back past this version. After that, choose which accounts keep the drive's Journal in an account's sheet in More (#554): two or more, kept in `data_dir/journal-accounts`, which goes before `config.json`, and as a sealed note on every account.
- **`size_gb`** is a bucket's free-tier size, for a service that doesn't report its free room. The Gateway counts what it has stored there against it.

Then, for each account, run `obsignet login account <id> /path/to/config.json`. It asks for the Recovery Phrases, then each secret named, with hidden input. It keeps them sealed in `data_dir/account-<id>` under that account's backend keys. It doesn't try them, because the sidecar serves only the running Gateway's accounts, so a wrong secret shows up at the next Unlock.

For Google Drive, `token` is the JSON that `rclone authorize "drive" <client_id> <client_secret>` prints, run on any computer with a browser. One OAuth client serves any number of Google accounts, each with its own token. Give it the `drive.file` scope and publish it: a client left in Testing gets refresh tokens that expire after 7 days. When rclone refreshes a token, the Gateway seals the new one.

On drive-like services (Google Drive, OneDrive, Dropbox, Box, pCloud, Koofr, MEGA), everything of Obsignet's sits in one folder named `Obsignet` at the account's root, so its folders with derived names are plain to tell from yours (#436). Don't rename or tidy it. Accounts that kept their Stores at the root before move them into it at the next Unlock, server-side with no re-upload: only folders with Obsignet's names move, and the Gateway checks none is left behind. If one is, the log says so and that account sits out the Unlock as failing, so nothing on it counts as lost, and the next Unlock tries again. Bucket services such as B2 are left as they are.

### Add Google Drive in the browser

A Google Drive account can be added from More instead, while Unlocked, with no config change or restart (#431):

1. In Google Cloud, make an OAuth client of type **Web application**, give it the `drive.file` scope, and publish it. Add the Gateway's `https://<gateway>/oauth/google` as an authorised redirect URI, as the browser reaches it.
2. Put its ID and secret in `.env` as `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET`, then recreate the Gateway. Without them, More doesn't offer Google Drive.
3. In More, choose **Add account → Google Drive**, type an ID for the account (one is suggested), and sign in to Google.

Google sends the browser back to the Gateway, which trades the sign-in for a token, seals it in `data_dir/account-<id>`, and starts the account at once. The accounts added this way are listed in `data_dir/accounts-added`, sealed too, and start again at each Unlock beside those in `config.json`. An account whose login is refused waits before it is tried again (30 min, doubling up to 6 h); that wait, and which reading of a saved password signed in, are kept in `data_dir/accounts-logins`, sealed under keys derived with the name `accounts-logins`, so a restart doesn't try it early. While fewer than two accounts are Journal Accounts, a new one becomes one; the Journal moves onto the pair at the next Unlock. An account ID can't be used twice. The sidecar runs whenever `RCLONE_RC_PASS` is set, even with no account listed.

### Add Koofr in the browser

A Koofr account needs no setup on the host (#555). In Koofr's web app, make an app password under **Preferences → Password → App passwords**. Then in More, choose **Add account → Koofr**, type an ID for the account (one is suggested), your Koofr email and the app password. The Gateway signs in through the sidecar and reads the free room first: if Koofr refuses, the sheet says so and nothing is saved. A Koofr email already used by another account is refused, naming that account. The app password is sealed like a Google token, and the email shows on the account's row.

At each Unlock the Gateway opens each account's secrets and gives the sidecar the accounts it can. It reads their free room then and every 5 minutes, and seals any token rclone has refreshed. At Lock it seals the latest tokens and drops them all. The Owner's `GET /status` lists them under `"accounts"`, each with its `room` and `state`: `"ok"`, or the error that leaves it out, such as a missing login. A failing account never stops the drive from opening, and Cleanup counts nothing on an account it couldn't list as lost, so Versions aren't marked damaged and nothing there is deleted. `serve` refuses to start with accounts listed in `config.json` but no `RCLONE_RC_PASS`.

New files go onto the accounts as they are Stored. Telegram counts as one of them, with unlimited room, and More lists it first (#438). Each sealed Chunk is cut into 4 data pieces and 2 parity pieces: Telegram takes the last parity piece, and the other 5 go one each on the accounts with the most free room. Any 4 rebuild it, so any 2 of those 6 places can be lost. A read fetches only the data pieces it needs, so it stays off Telegram, and rebuilds from parity only when one fails. With fewer accounts, one takes a second piece, never more than two. With fewer than 3 accounts with room, each Chunk is copied whole to each of them and to Telegram. Files under 1 MB get 3 copies, one of them on Telegram. A Version's objects all go to the same accounts, chosen before its first upload and kept across a restart. Files Stored before accounts stay on Telegram.

To cap how much of an account Obsignet uses, tap it under Storage Accounts in More and set **Use at most** in GB (#443). The drive's Journal records it, so it holds on every device and after a restore. At the limit the account takes no new pieces and new files go to the others; nothing already there moves. **No limit** takes it off.

The sidecar's addresses default to `obsignet-rclone:5572` (rc) and `obsignet-rclone:8080` (S3). A `"sidecar": {"rclone": {"rc": "…", "s3": "…"}}` section moves them; a top-level `"rclone"` section, as older configs have, still works. Its rc password is the `RCLONE_RC_PASS` environment variable (see [Home lab](#home-lab)).

Telegram accounts run without rclone, and need a `"telegram": {"proxy": "127.0.0.1:1080"}` section in `"sidecar"`, beside any `"rclone"` one, as the Storage Backend's, with `TELEGRAM_API_ID` and `TELEGRAM_API_HASH` set (#544).

## Restore from the Mirror

If Storage Accounts are banned or lost, the Mirror (ADR-0011) still holds the Journals, every Mirrored Folder and every Mirrored Compartment. With the Gateway stopped:

1. Add new accounts to `config.json` in place of the lost ones and log each in (`obsignet login account <id> /path/to/config.json`, and `obsignet login` for Telegram). Stores get the same names, derived from Recovery Phrase A.
2. With `RCLONE_RC_PASS` set, run `obsignet restore /path/to/config.json` when the Mirror is the bucket. Run `obsignet restore account <id> /path/to/config.json` when it is on the archive account (#546), with `telegram` as the id when that is Telegram. The command:
   - starts the accounts in `config.json` itself and asks for the Recovery Phrases, and for phrase C only if a secure Compartment is Mirrored;
   - rebuilds the Index from the Mirror's Journal;
   - puts each Mirrored Chunk whole, as One copy, on the highest account in the drive's order with room, Telegram included;
   - starts the Journal there with a Snapshot recording where the Chunks are now. The Journal goes through Telegram to the two Journal Accounts when both start, and stays on Telegram otherwise; without Telegram it needs both.
3. Start the Gateway and Unlock. Files outside Mirrored Folders show as damaged, since their Chunks were only on the lost accounts. Repair codes the restored files as their folders want, and the Mirror then follows the new Journal.

Restoring from the archive account keeps Archive folders' files where they are on it (#547). Each Mirrored Compartment comes back with its files, Guests and name. It gets new Stores: on its chosen accounts that survived, or every account when none did, and with its Journal on the Journal Accounts. Restoring Compartments needs Telegram, which holds their Content Stores.

The command refuses if a Journal Account, or Telegram, already holds a Journal. The one exception is a Telegram Journal Store holding only the old record that the Journal moved to the Journal Accounts: that is emptied and replaced. If it stops before writing the drive's Journal, run it again: Chunks already put are reused.

Until you restore, a Gateway Unlocked on the new accounts sees an empty drive, and leaves the Mirror untouched rather than emptying it to match.

## Unlock and Lock

A drive with Recovery Phrase B (ADR-0016) has two Unlock Keys and two transport key pairs. `obsignet fingerprint` shows one fingerprint for each pair of keys. After the first restart once phrase B is added, each browser shows the new fingerprints once to confirm, as after `obsignet unlock-key rotate`.

After every start the Gateway is Locked. There are two ways to Unlock:

- **From a browser**, through Cloudflare: the web app's Unlock screen wraps both phrases to the Unlock Key before it leaves the browser, so Cloudflare never sees it (ADR-0008). `POST /unlock` accepts nothing else; a plain phrase is refused.
- **On the Gateway host**, never through Cloudflare:

  ```sh
  docker exec -it obsignet /obsignet unlock /data/config.json
  ```

  It asks for phrase A, then B (hidden), and sends them over the local control socket.

`204` (or `Unlocked`) means Unlocked. `422` is a wrong phrase, and its body ends in `A` or `B` to say which; `400` a malformed one (a mistyped word is caught by the checksum) or one that wasn't wrapped to the current Unlock Key. After a failed attempt that Device must wait 1s, then 2s, 4s and so on up to 15 minutes (`429` with `Retry-After`).

To Lock again, `POST /lock` from a Device, or run `docker exec obsignet /obsignet lock /data/config.json` on the host (it talks to a local socket, `data_dir/control.sock`, which only the Gateway's user can open). Locking zeroes the keys in memory; there is no idle timer, so the drive stays Unlocked until you Lock it or the Gateway restarts.

## Adding Recovery Phrase B

A drive made before ADR-0016 has one Recovery Phrase. To give each layer of encryption its own root, Unlock it, then add phrase B in **More → Recovery Phrase B**, or on the host, where the phrase never passes through Cloudflare:

```sh
docker exec -it obsignet /obsignet migrate /data/config.json
```

Phrase B is shown once. Write it down, labelled B, next to phrase A. After you type three of its words back, Unlocking takes both phrases. Passkey Unlock needs one tap to hold both, or it is turned off. While Unlocked, the Gateway then seals everything again in the new format, one Version at a time. More shows how much is left under **Re-seal**, and a Lock or restart just resumes it at the next Unlock. Old Chunks are left for the usual Cleanup, which deletes them at the first Unlock a day or more later. Once nothing is left, two Snapshots trim the old Journal Records.

## Secure Compartments and Recovery Phrase C

A secure Compartment is sealed under a third phrase, C, in a third layer of encryption (ADR-0014). Tick **Secure** when making a Compartment in the web app. The first time, it shows Recovery Phrase C once, as two halves C1 and C2, then asks for three of its words back. On the host, where the phrase never passes through Cloudflare:

```sh
docker exec -it obsignet /obsignet key-c /data/config.json
```

Write C1 and C2 down, labelled, and keep them apart from phrases A and B. Losing phrase C loses every secure Compartment.

Unlock still takes only A and B. Secure Compartments stay closed until phrase C is typed, in the web app (tap the closed row in **Shared**) or on the host:

```sh
docker exec -it obsignet /obsignet open-secure /data/config.json
docker exec obsignet /obsignet close-secure /data/config.json
```

They close again with **Close secure** above the list, with `close-secure`, or at Lock. A wrong phrase C waits as a wrong Unlock does.

## Memory hardening limits

While Unlocked, the Master Key has to be in memory. At startup the Gateway turns off core dumps (`RLIMIT_CORE=0`, and on Linux a non-dumpable process, which also blocks other non-root users from reading its memory). Each Unlock puts the key in its own memory page that is pinned out of swap, and a second pinned page holds every browser's Session Secret; Lock zeroes both and releases them. If a page can't be pinned, Unlock fails rather than continuing unprotected. In a container, make sure `RLIMIT_MEMLOCK` allows at least two pages.

What this stops: the key reaching disk through swap or a crash dump, and ordinary users on the VM reading it.

What it does not stop:

- **Go may have copied the key.** The garbage collector moves data, and values passed around or held briefly on the stack can leave stale copies in ordinary memory. We keep the long-lived copy in one pinned page and wipe our temporary copies, but can't prove no other copy exists.
- **The cloud provider.** The VM's host can snapshot a running VM's memory, and nothing inside the VM can prevent that. ADR-0002 accepts this.
- **Root on the VM** while the drive is Unlocked can read the key.
- **Filenames can reach swap.** The Index (folder and file names, sizes, dates) is kept in ordinary memory, not pinned, so with swap on, parts of it can be written to disk. File content and keys never are. Turn swap off, or encrypt it, if names matter to you.

A Locked drive is safe against all of these. An Unlocked drive is as safe as the VM it runs on, so Lock it when you aren't using it.

## Home lab

The Gateway runs on the home-lab VM as its own Compose project, [`deploy/compose.yml`](../deploy/compose.yml), next to the home-lab stack but not part of it, so home-lab's deploys never restart it. It joins home-lab's `homelab-net` network, where `cloudflared` reaches it at `http://obsignet:8080` and it reaches Telegram through home-lab's `warp-socks5` at `gluetun:1080` (SOCKS5 inside gluetun's namespace, so on WARP behind its killswitch).

In `config.json`, set `"listen": "0.0.0.0:8080"` and `"storage": {"telegram": {"proxy": "gluetun:1080"}}`. In the tunnel, point the Gateway's public hostname at `http://obsignet:8080`.

Beside the Gateway runs its rclone sidecar (`obsignet-rclone`, ADR-0017), which will reach Storage Accounts such as Google Drive. It holds nothing until an Unlock, and its traffic leaves through `gluetun:1080` too. It and the Gateway share a private network, `obsignet-rclone`, with no way out. Its rc API takes a password, `RCLONE_RC_PASS`, which Compose gives both containers.

Once, on the VM, with `compose.yml`, `update.sh`, `config.json` and an `.env` holding `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` and `RCLONE_RC_PASS` (make one with `openssl rand -hex 24`) in one directory:

```sh
./update.sh   # verifies the newest image, pins it in image.env and starts the Gateway
docker compose --env-file .env --env-file image.env stop obsignet
docker run --rm -v obsignet-data:/data -v "$PWD/config.json:/c:ro" busybox install -o 65532 -g 65532 -m 600 /c /data/config.json   # owned by the Gateway's user
docker compose --env-file .env --env-file image.env run --rm obsignet init /data/config.json
docker compose --env-file .env --env-file image.env run --rm obsignet login /data/config.json
docker compose --env-file .env --env-file image.env up -d
```

Until `config.json` is in the volume, the Gateway started by `update.sh` exits and restarts; `stop` ends that.

An existing install that copies in a `compose.yml` with the sidecar must first add `RCLONE_RC_PASS` to `.env`, or Compose refuses the file: `echo "RCLONE_RC_PASS=$(openssl rand -hex 24)" >> .env`.

Turn on 2FA for the Storage Account before `login`, or soon after: sharing a Compartment (ADR-0010) hands channels to the Guest, which Telegram allows only once 2FA has been on for a while.

### Moving from a keepsafe deploy

Deploys made before #185 run as `keepsafe`, with the volume `keepsafe-data`. Once, put this repo's `deploy/compose.yml`, `update.sh` and `cutover.sh` in a new directory on the VM and run `./cutover.sh /path/to/old/keepsafe/dir`. It stops the old Gateway and sidecar, copies `keepsafe-data` into `obsignet-data` and checks the copy, takes the old `.env` (adding `RCLONE_RC_PASS` if it has none), and starts the new Gateway through `update.sh`. If that fails it prints how to start the old one again. Then point your crontab at the new `update.sh`, point the tunnel at `http://obsignet:8080`, and Unlock. Remove `keepsafe-data` once you are happy. Fingerprints are unchanged. On a new hostname, each browser asks once to confirm them, and Passkey Unlock must be set up again, since a passkey belongs to its hostname.

### Updates

`update.sh` deploys each new image, but only after checking where it came from. Run it from your own crontab (`crontab -e`, no root needed) every 5 minutes:

```
*/5 * * * * /path/to/obsignet/update.sh
```

Each run resolves `ghcr.io/mnp-gh/obsignet:main` to a digest. If it isn't the one already pinned, cosign (Sigstore's image, pinned by digest, run through Docker) verifies the build provenance CI attached to it: it must be signed for this repo's `release.yml` workflow on `main`, which publishes the image once `checks.yml` passes there. CI moves `:main` only after attaching that provenance, so a failed verification always means a real one. Only then is the digest written to `image.env` and the Gateway recreated from it, which Dozzle shows as a restart. So the drive Locks soon after each merge to main; Unlock it again from the web app. An image that fails verification is never run: the Gateway keeps its current image, and the next run tries again.

After the restart, `update.sh` waits up to 60 s for Docker's healthcheck (`obsignet health`, a request to the Gateway's own port) to pass. If it doesn't, the digest goes into `failed.env` and the earlier image is started again, which is one more Lock. Later runs skip that digest until a newer one is published. A run that finds another still going (`update.lock`) does nothing. `journalctl -t obsignet-update` shows each deploy, rollback and failure, with cosign's reason. The container's own logs are capped at 3 files of 10 MB.

To hold a version, comment out the cron line, put `OBSIGNET_IMAGE=ghcr.io/mnp-gh/obsignet:<sha>` in `image.env` and run `docker compose --env-file .env --env-file image.env up -d`.

### Container hardening

The Gateway's container has a read-only root filesystem (it writes only to `/data`), no Linux capabilities, `no-new-privileges`, half a CPU, at most 256 processes and threads, and a 512 MB memory limit, with `GOMEMLIMIT=450MiB` so Go collects garbage before the kernel would kill it. Pinning the Master Key needs no capability, only the `memlock` limit.

## Manual checklist

CI uses fakes for Cloudflare and Telegram, so run this once against the real services after any change to the Gateway's startup, Access or Telegram code:

- [ ] `init` prints two 24-word phrases and two fingerprints, and leaves `key-check-a`, `key-check-b` and `unlock-key` (mode 600) in `data_dir`; a second `init` refuses.
- [ ] `serve` without `proxy` refuses to start.
- [ ] `https://<your hostname>/status` returns `{"state":"locked",...}` after you sign in through Access as the Owner.
- [ ] Signing in as an email not in the Access policy is refused by Access; a request straight to the Gateway's port with no token (or only an identity header) returns `403`.
- [ ] A `POST` without the CSRF token returns `403`.
- [ ] Any other path returns `423` while Locked.
- [ ] `login` succeeds with the Storage Account, and `data_dir` then holds a `telegram-session` file with no readable text in it.
- [ ] `obsignet unlock` with a wrong phrase gives `422` and then `429`; with the right phrase `Unlocked`, and `/status` shows `"storage":"connected as <username>"`.
- [ ] While Locked, `GET /unlock-key` through Access returns the Unlock Key, whose fingerprint matches `obsignet fingerprint`; `POST /unlock` with a plain phrase returns `400`. After `obsignet unlock-key rotate`, `GET /unlock-key` returns the new key with no restart.
- [ ] Traffic reaches Telegram only through the proxy (check the proxy's connection log).
- [ ] While Unlocked, `GET /transport-key` returns the public key and `obsignet fingerprint` prints the same transport fingerprint `init` printed; while Locked `/transport-key` returns `423` and `obsignet fingerprint` says the Gateway is Locked.
- [ ] On a fresh Storage Account, the first Unlock creates two channels with random-looking titles, and `/status` reaches `"index":"ready"`. A second Unlock finds the same two channels instead of creating more. Journal messages are named `r-…` and `s-…`, and nothing is pinned.
- [ ] A 128 MB Chunk uploads and reads back (whole and a range in its middle), and a burst of uploads that hits FLOOD_WAIT slows down instead of failing (Gateway log).
- [ ] After recording some Changes, stop the Gateway, delete `data_dir` except the config, key check and Telegram session, start and Unlock: the Index rebuilds to the same state.
- [ ] Through Access, `POST /session` with a wrapped Session Secret returns `201` and an ID; a download with that ID returns a sealed body that the browser opens, with `X-Obsignet-Range` intact through Cloudflare; `DELETE /session` makes the next download `401`.
- [ ] Through Access, an upload of a file over 16 MiB (`POST /uploads`, then `PATCH` Parts) survives a page reload part-way, resumes from `HEAD /uploads/{id}`, and the file is Stored: its Chunks appear in the Content Store and `data_dir/staging` is left with only `manifest`.
- [ ] Lock returns `/status` to `"locked"` and `"storage":"disconnected"`, and a session opened before it gets `401` after the next Unlock.
- [ ] Restart the container: the Gateway is Locked and the tunnel reconnects by itself.
- [ ] Signed in as a Guest's email (in the Access policy): while Locked, `/identity` says `"role":"none"`, and `POST /unlock` and `POST /lock` return `403`. Once Unlocked and added to a Compartment, `/identity` says `"role":"guest"`, and `POST /compartments/list` lists only that Compartment.
- [ ] As a Guest, an upload through `/compartments/{id}/uploads` is Stored in the Compartment's Content channel and never appears in the drive. Renaming a file the Owner saved returns `403`, while renaming the Guest's own file works.
- [ ] `POST /copies` of a large file from the drive into a Compartment answers `202` at once, and the file shows as Staged until its Chunks appear in the Compartment's Content channel.
- [ ] As the Owner, `DELETE /compartments/{id}` with the right name deletes a Compartment, both channels included; a Guest gets `403`.
- [ ] Delete a Compartment's "· Journal" channel in Telegram. Within 10 minutes, or at the next write or Unlock, the Gateway logs the Shred, empties the other channel and removes `data_dir/compartments/<id>`.
- [ ] `POST /compartments` creates two channels, "<name>" and "<name> · Journal". After Lock and Unlock, `POST /compartments/list` still lists the Compartment.
