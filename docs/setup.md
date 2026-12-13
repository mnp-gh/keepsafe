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
| `listen` | Optional, default `127.0.0.1:8080`. Temporary until the tailnet listener replaces it. |

Secrets never go in this file. They are passed as environment variables, as each is introduced (see [`keys.md`](./keys.md)).

## Running

```sh
keepsafe serve /path/to/config.json
```

The Gateway starts **Locked**. `GET /status` reports `{"state":"locked"}`, and every other path returns `423`.

For local development only, `--insecure-direct` allows starting without a `proxy`.
