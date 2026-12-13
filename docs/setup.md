# Setup

How to bring up a Keepsafe Gateway, in order:

1. [Build the image](#container-image)
2. Write the [configuration](#configuration)
3. Set up the [tailnet](#tailnet)
4. [Create the drive](#first-run-create-the-drive) and write down the Recovery Phrase
5. Log in the [Storage Account](#storage-account-login)
6. [Run](#running) the Gateway, then [Unlock](#unlock-and-lock) it

Every key and secret involved is listed in [`keys.md`](./keys.md).

## Container image

The Gateway ships as a static Linux ARM64 binary on a distroless base, running as a non-root user. Its only volume is `/data`.

```sh
docker buildx build --platform linux/arm64 -t keepsafe .
docker volume create keepsafe-data
```

Put `config.json` in the volume with `"data_dir": "/data"`. The one-time commands run in the same image:

```sh
docker run -it --rm -v keepsafe-data:/data keepsafe init /data/config.json
docker run -it --rm -v keepsafe-data:/data -e TELEGRAM_API_ID -e TELEGRAM_API_HASH keepsafe login /data/config.json
```

Make sure the container's `RLIMIT_MEMLOCK` allows at least one memory page (see [Memory hardening limits](#memory-hardening-limits)), and that `proxy` is an address the container can reach (inside the container `127.0.0.1` is the container itself).

## Configuration

The Gateway reads one JSON file:

```json
{
  "data_dir": "/data",
  "owner_login": "you@example.com",
  "hostname": "keepsafe",
  "proxy": "127.0.0.1:1080"
}
```

| Field | Meaning |
|---|---|
| `data_dir` | The Gateway's only volume. Created with mode 700; the Gateway refuses to start if other users can access it. |
| `owner_login` | The one tailnet login allowed to call the Gateway. |
| `hostname` | The Gateway's name on the tailnet. |
| `proxy` | SOCKS5 address all Telegram traffic goes through. Required: the Gateway won't start without it. |

## Tailnet

The Gateway joins your tailnet itself (no Tailscale install on the host) and listens only there, on HTTPS port 443. Nothing is exposed publicly.

One-time, in the Tailscale admin console:

1. Enable **HTTPS certificates** (DNS settings). The certificate's hostname becomes public in certificate-transparency logs; its content never does.
2. Define `tag:keepsafe` in the access controls.
3. Create an auth key: **tagged `tag:keepsafe`, one-use, expiring**.

First start: pass it as `TS_AUTHKEY`. The node's identity is then kept in `data_dir/tsnet` and the key isn't needed again, so unset it. That directory holds the node's private key, so keep it private.

Every request is checked against the tailnet: only `owner_login` gets through, and anyone else gets `403` before any other handler runs. A tagged device never matches a login.

## Secrets

Secrets never go in the config file. They are passed as environment variables, as each is introduced (see [`keys.md`](./keys.md)).

## First run: create the drive

```sh
keepsafe init /path/to/config.json
```

Prints the 24-word **Recovery Phrase** once. Write it on paper and keep it in more than one safe place: it is the only copy, and losing it loses the drive. Nothing but a small sealed key check is left on disk, so a wrong phrase can be rejected at Unlock. Running it again refuses.

## Running

```sh
docker run -d --name keepsafe --restart unless-stopped -v keepsafe-data:/data \
  -e TS_AUTHKEY -e TELEGRAM_API_ID -e TELEGRAM_API_HASH keepsafe
```

(or `keepsafe serve /path/to/config.json` without Docker).

The Gateway starts **Locked**. From a Device on your tailnet, `GET https://<hostname>.<tailnet>.ts.net/status` reports `{"state":"locked"}`, and every other path returns `423`.

Build with `CGO_ENABLED=0` (as the container image does); the Tailscale libraries don't link with cgo on macOS.

For local development only, `--insecure-direct` allows starting without a `proxy`.

## Storage Account login

Create a dedicated Telegram account for the drive (never your personal one) and get an `api_id` and `api_hash` for it at <https://my.telegram.org>. Set them as environment variables for both `login` and `serve`:

```sh
export TELEGRAM_API_ID=... TELEGRAM_API_HASH=...
keepsafe login /path/to/config.json
```

It asks for the Recovery Phrase (hidden), then the Storage Account's phone number, the code Telegram sends, and the 2FA password if set. Only Telegram's session is kept, sealed under a key derived from the Master Key (ADR-0005); the phone, code and password are not stored. Run it once, with `proxy` configured.

All Telegram traffic goes through the SOCKS5 `proxy`. Without one the Gateway refuses to start; `--insecure-direct` skips the proxy for local development only.

After Unlock the Gateway connects to Telegram, and `GET /status` shows `"storage":"connected as <username>"`. If login hasn't been done it shows an error telling you to run `keepsafe login`. Lock disconnects, so a Locked Gateway has no Telegram connection at all.

## Unlock and Lock

After every start the Gateway is Locked. From a Device on your tailnet:

```sh
curl -X POST https://<hostname>.<tailnet>.ts.net/unlock -d '{"phrase":"word1 word2 ... word24"}'
```

`204` means Unlocked. `401` is a wrong phrase, `400` a malformed one (a mistyped word is caught by the checksum). After a wrong attempt that Device must wait 1s, then 2s, 4s and so on up to 15 minutes (`429` with `Retry-After`).

To Lock again, `POST /lock` from a Device, or run `docker exec keepsafe /keepsafe lock /data/config.json` on the host (it talks to a local socket, `data_dir/control.sock`, which only the Gateway's user can open). Locking zeroes the key in memory; there is no idle timer, so the drive stays Unlocked until you Lock it or the Gateway restarts.

## Memory hardening limits

While Unlocked, the Master Key has to be in memory. At startup the Gateway turns off core dumps (`RLIMIT_CORE=0`, and on Linux a non-dumpable process, which also blocks other non-root users from reading its memory). Each Unlock puts the key in its own memory page that is pinned out of swap, and Lock zeroes it and releases the page. If the page can't be pinned, Unlock fails rather than continuing unprotected. In a container, make sure `RLIMIT_MEMLOCK` allows at least one page.

What this stops: the key reaching disk through swap or a crash dump, and ordinary users on the VM reading it.

What it does not stop:

- **Go may have copied the key.** The garbage collector moves data, and values passed around or held briefly on the stack can leave stale copies in ordinary memory. We keep the long-lived copy in one pinned page and wipe our temporary copies, but can't prove no other copy exists.
- **The cloud provider.** The VM's host can snapshot a running VM's memory, and nothing inside the VM can prevent that. ADR-0002 accepts this.
- **Root on the VM** while the drive is Unlocked can read the key.

A Locked drive is safe against all of these. An Unlocked drive is as safe as the VM it runs on, so Lock it when you aren't using it.

## Manual checklist

CI uses fakes for the tailnet and Telegram, so run this once against the real services after any change to the Gateway's startup, tailnet or Telegram code:

- [ ] `init` prints a 24-word phrase; a second `init` refuses.
- [ ] `serve` without `proxy` refuses to start.
- [ ] The Gateway appears on your tailnet as `<hostname>`, and `https://<hostname>.<tailnet>.ts.net/status` returns `{"state":"locked",...}` from your own Device.
- [ ] The same URL from a Device signed in as a different tailnet user returns `403`.
- [ ] Any other path returns `423` while Locked.
- [ ] `login` succeeds with the Storage Account, and `data_dir` then holds a `telegram-session` file with no readable text in it.
- [ ] Unlock with a wrong phrase gives `401` and then `429`; with the right phrase `204`, and `/status` shows `"storage":"connected as <username>"`.
- [ ] Traffic reaches Telegram only through the proxy (check the proxy's connection log).
- [ ] Lock returns `/status` to `"locked"` and `"storage":"disconnected"`.
- [ ] Restart the container: the Gateway is Locked and the tailnet join does not need `TS_AUTHKEY` again.
