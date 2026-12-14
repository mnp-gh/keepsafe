*Since [ADR-0009](./0009-storage-backend-is-a-neutral-object-store.md), each Storage Backend seals its credentials under a key of its own, HKDF(Master Key, `keepsafe/v1/backend/<name>`); the decision stands.*

# The Telegram session is sealed under the Master Key, so a Locked Gateway is offline

The Gateway's Telegram session (the login for the Storage Account) is stored on disk as a sealed object under a key derived from the Master Key, and the Gateway connects to Telegram only after the Owner Unlocks it. A Locked Gateway therefore holds no key, no readable session and no Telegram connection. We chose this over keeping the session in plaintext so that a stolen or snapshotted disk on the rented VM ([ADR-0002](./0002-gateway-encrypts-not-devices.md)) cannot be used to take over the Storage Account.

## Considered Options

- **Plaintext session on disk**: the Gateway could reconnect to Telegram on its own after a restart, but anyone with the disk could act as the Storage Account.
- **Session wrapped by a separate passphrase or machine-bound key**: adds a second secret to manage, and a key stored on the same VM protects against nothing.

## Consequences

- After a restart nothing happens in the background (no Storing, no Journal writes) until the Owner Unlocks. Staged files wait.
- The one-time `keepsafe login` needs the Master Key, so it runs Unlocked or prompts for the Recovery Phrase.
- Unlock must be able to tell a wrong phrase from a right one before touching anything, so `keepsafe init` also writes a small sealed key-check file.
