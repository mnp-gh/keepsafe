*Superseded by [ADR-0006](./0006-cloudflare-tunnel-with-browser-wrapped-upload-keys.md).*

# Devices reach the Gateway over Tailscale, not Cloudflare Tunnel

The rest of the home lab is exposed through Cloudflare Tunnel, but the drive is not: Devices reach the Gateway only over Tailscale. Cloudflare's proxy decrypts HTTPS at its edge, and because the Gateway receives plaintext ([ADR-0002](./0002-gateway-encrypts-not-devices.md)), routing the drive through it would let a third party see every file. It would also limit uploads to 100 MB per request on the free plan.

## Consequences

- Every Device needs the Tailscale app, so there is no access from a browser on a machine the Owner doesn't control.
- Sharing links for other people (deferred past v1) will need a separate, deliberately public path and a fresh decision.
