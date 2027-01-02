---
name: Obsignet
description: A personal encrypted drive, printed like security paper.
colors:
  paper: "#eef1ea"
  sheet: "#f7f9f4"
  intaglio-ink: "#1f3b4d"
  on-ink: "#ffffff"
  on-ink-quiet: "#d3e0d9"
  text: "#15191c"
  muted: "#4a5853"
  hairline: "#c3cec6"
  guilloche: "#8fa9a0"
  staged: "#5a7570"
  danger: "#a3261a"
  pressed: "#e2e8e0"
  backdrop: "rgb(10 22 29 / 0.45)"
  paper-night: "#0f1e27"
  sheet-night: "#162a35"
  intaglio-ink-night: "#a9c9be"
  on-ink-night: "#0b1820"
  band-night: "#0a161d"
  on-band-night: "#e6ece6"
  on-band-night-quiet: "#a7b8b1"
  text-night: "#e6ece6"
  muted-night: "#a7b8b1"
  hairline-night: "#2b4250"
  guilloche-night: "#3e5c66"
  staged-night: "#86a59b"
  danger-night: "#ff8a7a"
  pressed-night: "#1b3340"
  backdrop-night: "rgb(0 0 0 / 0.6)"
  locked-sheet: "#26475b"
  locked-muted: "#c9d6cf"
  locked-hairline: "#3c5a6b"
  locked-pressed: "#2c5064"
typography:
  wordmark:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "20px"
    fontWeight: 650
    letterSpacing: "0.02em"
  page-title:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "24px"
    fontWeight: 650
    lineHeight: "32px"
  sheet-title:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 650
    lineHeight: "24px"
  body:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "16px"
    fontWeight: 400
    lineHeight: "24px"
  action:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 600
  label:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 600
    lineHeight: "20px"
  quiet:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: "20px"
  section:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 650
    lineHeight: "16px"
    letterSpacing: "0.06em"
  meta:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: "16px"
    fontFeature: "tnum"
  lock-state:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    letterSpacing: "0.02em"
  tab:
    fontFamily: "system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "12px"
    fontWeight: 500
    lineHeight: "16px"
  fingerprint:
    fontFamily: "ui-monospace, SF Mono, Menlo, monospace"
    fontSize: "15px"
    fontWeight: 500
    letterSpacing: "0.04em"
rounded:
  sm: "8px"
  md: "12px"
  lg: "16px"
spacing:
  xxs: "4px"
  xs: "8px"
  sm: "12px"
  md: "16px"
  lg: "24px"
  xl: "32px"
  xxl: "48px"
components:
  band:
    backgroundColor: "{colors.intaglio-ink}"
    textColor: "{colors.on-ink}"
    typography: "{typography.wordmark}"
    height: "96px"
  row:
    backgroundColor: "{colors.paper}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    padding: "8px 4px 8px 16px"
    height: "64px"
  row-pressed:
    backgroundColor: "{colors.pressed}"
  row-more:
    textColor: "{colors.intaglio-ink}"
    rounded: "22px"
    size: "44px"
  seal-stored:
    textColor: "{colors.intaglio-ink}"
    typography: "{typography.meta}"
    size: "20px"
  seal-staged:
    textColor: "{colors.staged}"
    typography: "{typography.meta}"
    size: "20px"
  button:
    backgroundColor: "transparent"
    textColor: "{colors.intaglio-ink}"
    typography: "{typography.label}"
    rounded: "{rounded.sm}"
    padding: "0 20px"
    height: "48px"
  button-primary:
    backgroundColor: "{colors.intaglio-ink}"
    textColor: "{colors.on-ink}"
    rounded: "{rounded.sm}"
    padding: "0 20px"
    height: "48px"
  button-danger:
    backgroundColor: "transparent"
    textColor: "{colors.danger}"
    rounded: "{rounded.sm}"
    padding: "0 20px"
    height: "48px"
  button-small:
    padding: "0 12px"
    height: "44px"
  input:
    backgroundColor: "{colors.sheet}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.sm}"
    padding: "12px"
    height: "48px"
  tab:
    backgroundColor: "{colors.paper}"
    textColor: "{colors.muted}"
    typography: "{typography.tab}"
    height: "56px"
  tab-current:
    textColor: "{colors.intaglio-ink}"
  fab:
    backgroundColor: "{colors.intaglio-ink}"
    textColor: "{colors.on-ink}"
    rounded: "28px"
    size: "56px"
  sheet:
    backgroundColor: "{colors.sheet}"
    textColor: "{colors.text}"
    rounded: "{rounded.lg}"
    padding: "8px 16px 16px"
  sheet-item:
    textColor: "{colors.intaglio-ink}"
    typography: "{typography.body}"
    padding: "0 16px"
    height: "52px"
  sheet-item-danger:
    textColor: "{colors.danger}"
  notice:
    backgroundColor: "{colors.intaglio-ink}"
    textColor: "{colors.on-ink}"
    typography: "{typography.quiet}"
    rounded: "{rounded.sm}"
    padding: "4px 8px 4px 16px"
    height: "48px"
  thumbnail:
    backgroundColor: "{colors.pressed}"
    rounded: "0px"
    size: "40px"
  stage:
    backgroundColor: "{colors.band-night}"
    textColor: "{colors.on-band-night}"
  stage-bar:
    backgroundColor: "{colors.band-night}"
    textColor: "{colors.on-band-night}"
    typography: "{typography.action}"
    padding: "0 8px 0 16px"
    height: "56px"
  shutter:
    backgroundColor: "{colors.on-band-night}"
    rounded: "36px"
    size: "72px"
---

# Design System: Obsignet

## Overview

**Creative North Star: "The Security-Paper Drive"**

Obsignet's drive is printed, not painted. The ground is pale security paper; the header band, the primary actions and the Stored seals are pulled in one intaglio blue-green ink; figures (counts and percentages) print quietly in Muted with tabular numerals. Safety state is a printed mark you can trust at a glance, a guilloche rosette with its word beside it, never a coloured pill or badge.

The folder owns the screen. Rows run as one continuous sheet on hairline rules, the shape of the iOS Files app, so the tool disappears into the task. Fine guilloche linework appears in exactly two places, the band and the seals, and that scarcity is what makes it read as a mark of authenticity rather than decoration. At night the paper turns to deep intaglio; when the Gateway is Locked the whole shell prints in negative so the state cannot be missed.

It refuses the grey list with one blue accent, the SaaS dashboard, the hacker terminal and anything playful.

**Key Characteristics:**
- One ink, one paper, one red for counts and percentages; danger red only for destructive acts and errors.
- State is said in words beside a printed mark: Unlocked/Locked, Stored/Staged.
- Hairlines, not cards; a flat sheet with no shadows, only the action sheet lifted over its backdrop.
- Phone first at 390 wide, 44px minimum targets, an 8px grid.
- System sans throughout; the character comes from ink, paper and linework, not from a display face.

## Colors

Two inks on a pale green-grey paper, with a night printing and a negative printing for Locked.

### Primary
- **Intaglio Ink** (#1f3b4d): the header band, primary buttons, the FAB, the notice, the Stored seal, fingerprints, row and sheet-item action text, focus rings, the selection tick and text selection. At night it lightens to Intaglio Ink Night (#a9c9be) for text and seals, while the band itself prints on Band Night (#0a161d).
- **Band Night** (#0a161d) with **On Band Night** (#e6ece6) and **On Band Night Quiet** (#a7b8b1): the band at night, and the full-screen player and camera stage in both themes.
- **On Ink** (#ffffff) and **On Ink Quiet** (#d3e0d9): wordmark, band actions and notice text; the lock-state mark and the breadcrumb trail.

### Secondary
- **Danger** (#a3261a, night #ff8a7a): destructive buttons and sheet items, invalid-field borders and error text.

### Neutral
- **Paper** (#eef1ea, night #0f1e27): the page, the tab bar and the upload strip.
- **Sheet** (#f7f9f4, night #162a35): raised surfaces that hold input: the action sheet and text fields.
- **Text** (#15191c, night #e6ece6) and **Muted** (#4a5853, night #a7b8b1): names and body; metadata, section headings, idle tabs, field borders.
- **Hairline** (#c3cec6, night #2b4250): every rule between rows, facts and sheet items.
- **Guilloche** (#8fa9a0, night #3e5c66): the band's authored guilloche pattern only, at 0.28 opacity.
- **Staged** (#5a7570, night #86a59b): the dashed Staged seal; a 3:1 graphic, never body text.
- **Pressed** (#e2e8e0, night #1b3340): the pressed and selected row.
- **Backdrop** (rgb(10 22 29 / 0.45), night rgb(0 0 0 / 0.6)): the scrim behind the action sheet, and nothing else.

### Named Rules
**The Printed Mark Rule.** A state is an unboxed linework mark plus its word: the rosette solid in Intaglio Ink for Stored, the same drawing dashed in Staged for Staged, its word in Muted meta type; the lock glyph plus "Unlocked" or "Locked" in On Ink Quiet; the lock glyph plus "File Password" for a protected file. No pills, badges, boxes or tinted chips.

**The Quiet Figures Rule.** Counts and percentages (folder totals, selection counts, the Recovery Phrase word tally, the upload percentage) print in Muted with tabular numerals, never in a colour of their own: red reads as an error. Fingerprints print in Intaglio Ink. Danger is the only red, for errors and destructive acts.

**The Negative Shell Rule.** Locked inverts the shell: by day the paper becomes Intaglio Ink and the band becomes paper (Locked Sheet #26475b, Locked Hairline #3c5a6b); at night Locked prints in the day palette. Locked must always look unlike Unlocked in the same theme.

**The Dark Stage Rule.** The full-screen media stage (player and camera) is the one place Band Night is the ground in the day theme: photos and video read against a dark surround whatever the theme. On the stage the tokens remap to the night printing (text and ink #e6ece6, muted #a7b8b1, hairline #2b4250, sheet #162a35, danger #ff8a7a). Nothing else in the day theme sits on Band Night but the night band itself.

## Typography

**Body Font:** system-ui (with -apple-system, Segoe UI, Roboto, sans-serif). **Mono:** ui-monospace (SF Mono, Menlo) for fingerprints and code only.

The platform face keeps the drive native on every phone; hierarchy comes from weight (400, 600, 650) and a tight size ramp, not from a second family.

### Hierarchy
- **Wordmark** (650, 20px, 0.02em): "Obsignet" in the band, nowhere else.
- **Page title** (650, 24px/32px): form screens (Unlock, pin confirm).
- **Sheet title** (650, 17px/24px): action sheets and confirms; wraps anywhere.
- **Body** (400, 16px/24px): row names, sheet items, inputs (16px keeps iOS from zooming).
- **Action** (600, 15px): band actions such as Select, selection-mode tabs.
- **Label** (600, 14px/20px): field labels, buttons' small variant.
- **Lock state** (400, 13px, 0.02em): the Unlocked/Locked word beside its glyph in the band.
- **Quiet** (400, 14px/20px): helper text, errors, notices, fact terms.
- **Section** (650, 13px/16px, 0.06em, uppercase): the list heading that is the page's own h1 or h2 ("Drive", "Gateway"), with its count in Muted at the right.
- **Meta** (400, 13px/16px, tabular figures): row metadata and the seal's word.
- **Tab** (500, 12px/16px; 650 when current).
- **Fingerprint** (mono 500, 15px, 0.04em; 18px/28px on the pin screen) in Intaglio Ink.

## Layout

Phone first at 390 wide. Content column caps at 760px centred (forms at 560px, the desktop sheet at 480px). Spacing runs on an 8px grid with 4px and 12px half steps (4, 8, 12, 16, 24, 32, 48); the page gutter is 16px.

The band is sticky: a 56px bar (wordmark left, Select and lock state right) over a 40px breadcrumb row (shown at the root too), plus the safe-area inset. Rows are 64px; each ends in a 20px seal with its word and a 44px ⋯ target. From the bottom up: a 56px tab bar (Drive, Trash, More, or Move/Delete in selection mode), the strip above it (the upload in progress with a 2px progress rule, or, in the same spot, the persistent "Gateway is catching up" strip after a 507), the notice above that, and a 56px FAB at the right edge 80px up (144px when the strip shows). The page reserves 160px of bottom padding for this stack.

Thumbnails and icons share one 40px column at the start of a row: a thumbnail is 40px, and a 24px icon carries 8px side margins to fill the same width, so names align whether a row has a thumbnail or not.

The player and camera fill the screen (fixed, inset 0, safe-area padding top and bottom): a 56px bar, the stage filling the rest with the media centred inside 16px gutters, and for the camera a controls block (max 560px, 16px padding) at the bottom. Stacking runs: the stage at z-index 4, the notice at 5 so it is never hidden behind the player or camera.

One breakpoint: at 720px the action sheet stops rising from the bottom and centres as a dialog.

**The One Sheet Rule.** A folder is one continuous sheet of rows separated by 1px Hairlines, top and bottom; no cards, no gaps between rows, no zebra striping.

## Elevation & Depth

Flat. Depth is tonal: Paper underneath, Sheet for surfaces that take input, Pressed for touch, Intaglio Ink for the FAB and the notice.

**Shadow Vocabulary**
- None. No element casts a `box-shadow`.
- The action sheet alone is lifted, by the Backdrop scrim behind it rather than by a shadow.

**The One Lift Rule.** Only the action sheet sits above the drive, over the Backdrop. The FAB and the notice separate by solid ink, not by shadow; rows, the band, the tab bar and fields are flat. The full-screen stage is not a lift: it replaces the drive outright, with no scrim and no shadow.

## Shapes

Rows and lists are square-edged and ruled. Controls are gently rounded (8px) for buttons, inputs, the notice and the fingerprint plate; the desktop sheet is 12px; the phone sheet rounds only its top corners (16px). Thumbnails are square-cornered (0 radius, by the user's choice), framed by a 1px Hairline, like a print tipped into the sheet. Single-target icon controls are true circles: the 44px ⋯ (22px radius), the 56px FAB (28px radius) and the 22px selection tick (1.5px Intaglio Ink ring, filled when selected).

Icons are 24px line drawings on a 24 grid, 1.5px stroke, round caps and joins, drawn in currentColor. The shutter is the one drawn control: a 72px ring (3px border) with a mark inside that changes shape with the mode (see Shutter). Seal linework is finer (0.7px) on a 20 grid: a rim circle (r 9.4) and six loops (ellipses 8 by 3.2, rotated every 30 degrees) with an open centre.

## Components

### Band
The intaglio header. Intaglio Ink ground (Band Night at night) with an authored guilloche line pattern (`public/guilloche.svg`, 0.5px strokes, used as a mask repeated across the band) filled in Guilloche at 0.28 opacity. Holds the wordmark, band actions (44px, Action type) and the lock state: an unboxed printed mark, the lock or unlock glyph plus the word in Lock state type and On Ink Quiet. The breadcrumb row beneath scrolls horizontally, earlier crumbs underlined at 40 percent, the current crumb bold in On Ink.

### Rows
Files-app rows. 64px, 16px gap between icon, text and seal; name in Body Text with ellipsis, metadata in Meta Muted. The main area is the tap target (open folder or download); the ⋯ button opens the action sheet. Pressed and selected rows take Pressed. Mirrored folders show the mirror glyph in Intaglio Ink.

**Meta line.** One line only; it truncates with an ellipsis. A protected file leads it with the protected mark: an unboxed 13px lock glyph (nudged 2px down, 4px gap) plus the words "File Password", first so a narrow row cuts the date rather than the mark.

**Thumbnail.** A 40px square image (object-fit cover) in the icon column, square corners, a 1px Hairline frame and Pressed behind it while loading. The file icon stands in until it loads, if it fails, and always for protected files, which carry no thumbnail.

**Compartment row.** A Compartment (ADR-0010) lists like a folder, with the strongbox mark (a box, its lid rule and a keyhole, same 1.5 stroke) in the icon column, "Compartment" as its meta line and, where a file's seal sits, its sharing word in Meta Muted: "Only you", "Shared with N" (N in tabular figures), or "Kept by <email>" ("Kept by you" for the Keeper), truncating at 40 percent of the row. Never a pill or a count badge.

### Seal (signature)
The guilloche rosette and its word. One drawing, a rim plus six loops at a 0.7 stroke with an open centre. Stored draws it solid in Intaglio Ink; Staged draws it dashed (1.4 1.1) in Staged. Less protected, a Stored file without its chosen protection yet, draws every other loop, solid, in Staged. The word always follows in Meta Muted. For the Owner, outside Select mode and the Trash, the seal is its own 44px button between the file and the ⋯, opening a sheet of how the file is kept.

### Buttons
Quiet ink-on-paper controls. 48px tall, 8px radius, 20px side padding, Label weight. Default: transparent with a Hairline border and Intaglio Ink text. Primary: Intaglio Ink fill, On Ink text. Danger: Danger border and text, no fill. Small: 44px, 12px padding, 14px. Wide: full width less the 16px gutters. Pressed nudges down 1px; disabled drops to 0.45 opacity. Focus is the global 2px Intaglio Ink outline at 2px offset.

### Inputs
48px minimum, 12px padding, 1px Muted border, 8px radius, Sheet fill, 16px Body. Invalid swaps the border to Danger with Quiet error text below. Checkboxes are 20px with Intaglio Ink accent inside a 44px label row.

### Tabs and FAB
Tab bar on Paper with a Hairline top rule; tabs are 56px, icon over 12px label, Muted when idle, Intaglio Ink and 650 when current. The Owner has Drive / Shared / Trash / More; a Guest has Files / Trash / More, with no Lock. Trash shows every space's Trash on one page: a Drive section first (the Owner's only), then a section per Compartment that holds anything, each ending in its own Danger "Empty <space>'s Trash". In selection mode the bar swaps to Move, Copy (the Owner's only) and Delete as inline icon-plus-label actions (Delete in Danger). The FAB is a 56px Intaglio Ink circle with a plus.

### Action sheet
Rises from the bottom on a phone (16px top radius, 85dvh cap), centres at 720px and up. Sheet fill, Sheet title, then a full-bleed list of 52px sheet items in Intaglio Ink on Hairline rules, the last without a rule beneath. An Entry's ⋯ sheet prints its facts under the title in Meta Muted (the row's metadata in full; "Folder" for a folder), and each action leads with its 20px line glyph in Muted, 16px before the label. A destructive item sits directly under a 2px Hairline rule, with no gap, in Danger, its glyph too. **Barred item:** an action the viewer may not take stays in the list, label and reason both in Muted, the reason in 13px on its own line beneath ("Only asha@… or the Owner can change this."), and pressing it does nothing; a barred destructive item is Muted too, never Danger. Typed-name confirms (Shred) keep the Danger button disabled until the name matches as file names compare. Confirms end in a right-aligned Cancel plus a button that names its action. The name-clash prompt (Replace / Keep Both / Skip, with "Apply to the remaining N") makes only the non-destructive Keep Both primary; Replace and Skip stay default.

### Upload step
Every upload and camera batch ends on one sheet: the title ("Upload 3 files to Wedding"), the names in Quiet, then the File Password field with Show and Generate. Under it a printed protection note: the lock glyph plus "Protected with a File Password" in Intaglio Ink at 600 once the password is long enough, otherwise "Not protected by a File Password" in Muted. Where the space asks always, the primary reads "Upload 3 protected" and stays disabled until then, and a Muted underlined "Upload without a File Password" below leads to a second confirm. Where it's optional, the fields stay hidden behind "Protect" and the primary reads "Upload 3". No colour of its own for either state.

### Notice
One at a time, above the stack: Intaglio Ink ground, On Ink text, no shadow, 8px radius, 48px tall, optional underlined action (Undo) at 44px. Rises in 200ms and leaves after 6 seconds.

The clipboard notices follow setting a File Password. On success: "Your File Password is in the clipboard. Save it somewhere safe." On failure: "Couldn't copy your File Password. Write it down now: it can't be recovered." The notice sits at z-index 5, above the player and camera.

### File Password sheet
The action sheet in form mode, for setting a File Password or opening a protected file. Setting leads with the warning line in 600 weight ("A forgotten File Password can't be recovered, not even with your Recovery Phrase."), then one field with a small Show/Hide button beside it (8px gap), and a Quiet hint: at least 8 characters, and that it is copied to the clipboard when set. The actions are Cancel plus a primary "Set File Password", disabled until the password reaches 8 characters. In open mode the button reads "Open"; a wrong password turns the field invalid and replaces the hint with a Danger inline error ("That File Password doesn't open this file."), announced as an alert.

### Player and camera stage
Full screen on Band Night in both themes (The Dark Stage Rule). A 56px bar carries the name (600, single line, ellipsis) and a plain "Close" text action in Action type; the camera bar also shows the lock plus "File Password" mark, in Lock state type, when the capture will be protected. Close is disabled while recording. The media sits centred at its own aspect, never cropped; video fills the width and audio caps at 560px. Status lines on the stage use Quiet, errors Danger.

### Shutter
A 72px ring, 3px border in the stage's text colour (#e6ece6), around a ::after mark in the same colour: a 56px dot for a photo, a 32px dot for video, and a 26px square with 2px corners while recording. While recording, "Recording" and the elapsed time (m:ss, 15px) sit to the left; the switch-camera icon button sits to the right. There is no red ink anywhere on the camera. Above the shutter, Photo and Video are a radio pair in 14px 600 uppercase (0.06em), Muted when idle and Text underlined (6px offset) when current; both lock while recording.

### Camera review
After a capture the controls give way to a review block (max 560px, 16px padding, 8px gap): an optional name field whose placeholder is the timestamp name ("Photo 2026-12-15 11.42.03"), then Retake as a default button and Upload as the primary.

### Catching-up strip
When the Gateway answers 507, a persistent single-column strip takes the upload strip's place above the tab bar (Paper, Hairline top rule, 13px/16px) and says the Gateway is catching up until a save succeeds.

### Facts and fingerprints
More's facts are a two-column ruled list (9rem term column, terms in Quiet Muted). Fingerprints are mono in Intaglio Ink; on the pin screen they sit in a 16px-padded plate with a Hairline border.

## Do's and Don'ts

### Do:
- **Do** state safety in words: "Unlocked"/"Locked" in the band, "Stored"/"Staged" beside every file's seal.
- **Do** keep Intaglio Ink (#1f3b4d) as the only action and band colour; secondary actions are ink text on paper.
- **Do** make only the non-destructive choice primary when a prompt offers several (Keep Both, not Replace).
- **Do** print counts and percentages in Muted with tabular numerals.
- **Do** rule lists with 1px Hairline (#c3cec6) and keep rows 64px with a 44px ⋯ target.
- **Do** keep every touch target at least 44px and every field at 16px text.
- **Do** invert the shell when Locked, in both day and night themes.
- **Do** honour reduced motion: all animation and transitions off.
- **Do** show a protected file with the lock glyph plus "File Password", first in its single-line meta.
- **Do** put the player and camera on Band Night (#0a161d) in both themes, closed by a plain "Close" text action.

### Don't:
- **Don't** show state as a coloured pill, badge, box or tinted chip; use the printed mark and its word.
- **Don't** put guilloche anywhere but the band and the seals.
- **Don't** wrap rows or groups in cards or add a `box-shadow` anywhere; only the action sheet lifts, over the Backdrop.
- **Don't** print counts, percentages or fingerprints in red; red is Danger (#a3261a), for errors and destruction only, and fingerprints are Intaglio Ink.
- **Don't** use red for recording; the shutter changes shape (dot to square), not colour.
- **Don't** round thumbnails; they are 40px squares framed by a 1px Hairline.
- **Don't** add a second accent colour, a gradient fill, or a display typeface.
- **Don't** make it look like a SaaS dashboard, a hacker terminal or anything playful.
