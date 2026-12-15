# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

One Owner, the only person who Unlocks and the only one who sees the whole drive, and Guests (in v1, the Owner's fiancée), who sign in with their own Cloudflare Access email and see only the Compartments the Owner shares with them. The Owner uses the web app mostly on a phone browser (Android, iPhone), and also on a Mac. Their day-to-day job is organising a drive: browsing folders, uploading, downloading, renaming, moving, making folders and deleting, the way they would in the iOS Files app or iCloud Drive.

## Product Purpose

Keepsafe is a personal, iCloud-Drive-like drive whose bytes live encrypted in a Storage Backend (a dedicated Telegram account in v1), fronted by the Gateway, a single Go service reached through a Cloudflare Tunnel. The web app is the browser UI for it. Success: the Owner can do everything a file drive needs from any browser, and recover from mistakes (Trash, Versions) and restarts (Unlock), without Cloudflare ever seeing file contents or names.

## Positioning

Files and their names are encrypted in the browser before they leave it, and the whole drive can be rebuilt from the Storage Backend plus the Owner's 24-word Recovery Phrase. No hosted drive can claim both.

## Operating Context

- The Gateway may be Locked after a restart; the Owner Unlocks it from the browser with the Recovery Phrase.
- Saves are Staged on the Gateway and Stored to Telegram in the background, so a file has a visible Staged/Stored state.
- Staging can fill up; the Gateway then answers 507 and the app says "Gateway is catching up".
- Mirrored Folders are also copied to a Cloudflare R2 bucket.
- A Compartment's Keeper owns its Telegram channels and can Shred it from the Telegram app, so a Compartment with a Keeper may vanish at any time.

## Capabilities and Constraints

- Browse, upload, download, rename, move, make folders, delete to Trash, restore from Trash, restore a Version, mark a folder Mirrored, share a Compartment with a Guest, copy files into and out of it, Shred it.
- Name clashes ask Replace / Keep Both / Skip; concurrent edits produce Conflict Copies.
- Versions and Trash are kept for 30 days.
- The browser pins the transport key's and Unlock Key's fingerprints on first use; a changed fingerprint is a hard error.
- The Session Secret and File Passwords live in memory only, never in browser storage, so a reload starts a new session.
- Vocabulary follows GLOSSARY.md (Entry, Version, Staged, Stored, Trash, Mirror, Conflict Copy, Unlock, Lock, Compartment, Guest, Keeper, Shred).
- File Passwords on single files, chosen on the last step of every upload or camera batch (one password per batch), or later from the file's menu. Each space asks for one on every upload (skipping it takes a second, confirmed tap) unless the Owner makes it optional for that space; the drive and new Compartments ask by default. They are entered once, copied to the clipboard, and remembered only for the tab. Protected files have no thumbnails.
- Thumbnails for images and video, a full-screen player for media the browser can play, and a camera inside the page whose captures never land outside Keepsafe.

## Brand Commitments

None yet.

## Evidence on Hand

No real screenshots, logos or user content. Do not invent usage numbers or claims.

## Product Principles

- The tool disappears into the task: familiar file-drive affordances, no invented ones.
- Always show the truth about safety: Locked/Unlocked, Staged/Stored, and pin failures are stated plainly, never hidden.
- Mistakes are recoverable and the UI shows how (Trash, Versions).
- Nothing secret is remembered by the browser beyond the session.

## Accessibility & Inclusion

WCAG 2.2 AA: contrast, full keyboard use, visible focus, screen-reader labels, reduced motion, 44px touch targets.
