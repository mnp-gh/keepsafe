# Setup

Work in progress: each M2 issue adds its steps here, and the container image issue completes the guide.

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

## Running

```sh
TS_AUTHKEY=tskey-... keepsafe serve /path/to/config.json
```

The Gateway starts **Locked**. From a Device on your tailnet, `GET https://<hostname>.<tailnet>.ts.net/status` reports `{"state":"locked"}`, and every other path returns `423`.

Build with `CGO_ENABLED=0` (as the container image does); the Tailscale libraries don't link with cgo on macOS.

For local development only, `--insecure-direct` allows starting without a `proxy`.
