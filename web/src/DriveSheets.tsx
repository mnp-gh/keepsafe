import type { ReactNode } from "react";
import { AddSheet } from "./AddSheet";
import { moveEntry, newFolder } from "./api";
import type { ClashQuestion, Each } from "./batch";
import { Camera } from "./Camera";
import { ClashPrompt } from "./ClashPrompt";
import type { Entry, Session } from "./gateway";
import { KeptPasswords, PasswordSheet, UploadSheet } from "./Password";
import { CopyPicker, FolderPicker } from "./Pickers";
import { NewCompartment } from "./Shared";
import { Sheet } from "./ui";
import type { CopyTarget } from "./useChanges";
import type { Passwords } from "./usePasswords";
import type { Sheets } from "./useSheets";
import type { Crumb } from "./useTrail";
import { parentID, type Uploads } from "./useUploads";

/** What the Drive's sheets act on: the open space and folder, and the Drive's batches, uploads and File Passwords. */
export interface SheetsContext {
  session: Session;
  here: Session;
  space: Crumb | undefined;
  spaceKey: string;
  folder: Crumb;
  uploadsRequired: boolean;
  each: Each;
  copyTo: (entries: Entry[], target: CopyTarget) => void;
  onSelect: (selected: null) => void;
  uploads: Uploads;
  passwords: Passwords;
  clash: ClashQuestion | null;
}

const items = (count: number) => (count === 1 ? "1 item" : `${count.toLocaleString()} items`);

function Adding({ sheets, at }: { sheets: Sheets; at: SheetsContext }) {
  const { setAdding, setCamera } = sheets;
  const { here, folder, each, uploads } = at;
  const { picker, folderPicker, setPreparing } = uploads;
  return (
    <AddSheet
      title={`Add to ${folder.name}`}
      onClose={() => setAdding(false)}
      onUpload={() => (setAdding(false), setPreparing(true), picker.current?.click())}
      onCamera={() => (setAdding(false), setCamera(true))}
      onUploadFolder={"webkitdirectory" in HTMLInputElement.prototype ? () => (setAdding(false), setPreparing(true), folderPicker.current?.click()) : undefined}
      onFolder={(name) => each([{ name }], ["keep_both", "skip"], (item, onClash) => newFolder(here, folder.id, item.name, onClash), { working: `Making ${name}…` })}
    />
  );
}

function PlaceSheets({ sheets, at }: { sheets: Sheets; at: SheetsContext }) {
  const { moving, setMoving, copying, setCopying, making, setMaking } = sheets;
  const { session, here, space, spaceKey, each, copyTo, onSelect } = at;
  return (
    <>
      {moving && (
        <FolderPicker
          session={here}
          spaceKey={spaceKey}
          root={space?.name ?? "Drive"}
          title={`Move ${moving.length === 1 ? "1 item" : `${moving.length} items`} to…`}
          action="Move here"
          onClose={() => setMoving(null)}
          onPick={(target) => {
            const entries = moving;
            setMoving(null);
            onSelect(null);
            void each(entries, ["keep_both", "skip"], (entry, onClash) => moveEntry(here, entry.id, parentID(target), onClash), { working: `Moving ${items(entries.length)}…` });
          }}
        />
      )}
      {copying && (
        <CopyPicker
          session={session}
          from={space?.space}
          count={copying.length}
          onClose={() => setCopying(null)}
          onPick={(target) => {
            const entries = copying;
            setCopying(null);
            onSelect(null);
            copyTo(entries, target);
          }}
        />
      )}
      {making && <NewCompartment session={session} onClose={() => setMaking(false)} />}
    </>
  );
}

function UploadSheets({ at }: { at: SheetsContext }) {
  const { folder, uploadsRequired, uploads, passwords } = at;
  const { pending, setPending, fresh, uploadFiles } = uploads;
  if (!pending) return null;
  return (
    <UploadSheet
      names={(fresh ?? pending).map((file) => file.name)}
      already={fresh && pending.length - fresh.length}
      where={folder.name}
      required={uploadsRequired}
      onCancel={() => setPending(null)}
      onUpload={(given, copied) => {
        const files = fresh ?? pending;
        setPending(null);
        if (given && copied) passwords.keep(files.map((file) => file.name), given, copied);
        void uploadFiles(files, given ?? undefined);
      }}
    />
  );
}

/**
 * The Drive's sheets, in the order they stack: Add, Move, Copy, a new
 * Compartment, a name clash, File Passwords, the player, the Camera, and the
 * upload waiting for its File Password choice.
 */
export function DriveSheets({ sheets, at, player }: { sheets: Sheets; at: SheetsContext; player: ReactNode }) {
  const { clash, passwords } = at;
  const { password, seeingKept, setSeeingKept, kept, setKept } = passwords;
  return (
    <>
      {sheets.adding && <Adding sheets={sheets} at={at} />}
      <PlaceSheets sheets={sheets} at={at} />
      {clash && <ClashPrompt question={clash} />}
      {password && <PasswordSheet question={password} />}
      {seeingKept && (
        <Sheet title="This session's File Passwords" onClose={() => setSeeingKept(false)}>
          <KeptPasswords kept={kept} onClear={() => (setKept([]), setSeeingKept(false))} />
        </Sheet>
      )}
      {player}
      {sheets.camera && <Camera onDone={(files) => (sheets.setCamera(false), at.uploads.setPending(files))} onClose={() => sheets.setCamera(false)} />}
      <UploadSheets at={at} />
    </>
  );
}
