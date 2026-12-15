---
version: 1
slug: "web-src-app-tsx"
primary_target: "web/src/App.tsx"
related_targets: []
---

# Keepsafe web app (#44)

Scope: the whole browser app: Unlock, first-use pin confirm, Drive (folders, upload, download, rename, move, new folder, delete, Mirror, Versions), Trash, More (Gateway status, fingerprints, Log out, Lock). Mode: Operate. Phone first (390 wide), also desktop.
Audience and job: the Owner organising their drive day to day; success is a daily driver on the phone, everyday actions in one or two taps.
Constraints: WCAG 2.2 AA; 44px targets; Files-app list shape; no new controls beyond those chosen; must not look like a SaaS dashboard, a hacker terminal, playful, or hide safety state. Light follows the system: paper by day, deep intaglio at night.
Compartments (#112): a Shared tab lists Compartments as strongbox rows with a printed sharing word; the FAB there makes one (the name titles its Telegram channels); a Compartment opens like a folder ("Shared › Wedding"), and Upload, New Folder and Select act on the open space; the Trash tab groups every space's Trash, Drive first. Its ⋯ sheet: Guests (list plus add), Make Keeper (Guest picker, @username, the Storage Account's 2FA password, can't-be-undone warning; gone once kept), Shred (Danger, type the name). Copy to… sits in every ⋯ sheet and the Select bar: spaces first, then folders. Guests land on their Compartments (one opens straight in), tabs Files / Trash / More, with actions they can't take shown barred with a reason. A login with role "none" sees one of two Notices (Locked: ask the Owner; Unlocked: nothing shared yet).
Decisions: row tap downloads a file or opens a folder; ⋯ per row opens an action sheet; Select in the header band switches the tab bar to Move / Delete; Delete goes to Trash at once with Undo, Purge and Empty Trash confirm; clashes ask per file with "Apply to the remaining N"; Versions from ⋯ as a sheet; Lock only under More, with a confirm; the header states Unlocked/Locked in words.

## Direction contract

THESIS: A drive printed like security paper: state is a printed mark you can trust at a glance, never a coloured pill. It refuses the grey list with one blue accent.
OWN-WORLD: Pale security-paper ground, intaglio blue-green ink for the header band, primary actions and Stored seals; counts and percentages in Muted; fine guilloche hairlines only in the header band and the seal glyphs. Hairline rules, no cards, no shadows but the action sheet.
STORY: The Owner sees the folder as one continuous sheet, reads each file's seal and word (Stored or Staged), taps to open or download, ⋯ to act, and always sees Unlocked/Locked and catching-up state in plain words.
FIRST VIEWPORT: 112px intaglio band with guilloche, Keepsafe left, Select and the Unlocked label right, breadcrumb under it; 64px rows on hairlines, each ending in a 20px rosette plus its word and a 44px ⋯; upload strip above the tab bar; 56px intaglio FAB bottom-right; Drive / Trash / More tabs.
FORM: assigned, position 7 of the grounded list (security printing), seed:e66061ade0915620. Raises: printed-mark states in three ink values (centre rail); rosette completeness as the one progress ramp (star atlas); the folder owns the screen (zoo map); 8px grid (Crouwel); Locked inverts the shell (Ikeda).
FINISH: "unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance"
