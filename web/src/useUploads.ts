import { useEffect, useEffectEvent, useRef, useState } from "react";
import { folderMaker } from "./api";
import { UPLOAD_PACE } from "./batch";
import { UPLOAD_PART_SIZE, overheadOf, protectedSize } from "./crypto/obsignet";
import { alreadyThere, folderFinder, type Session } from "./gateway";
import { protect } from "./protection";
import { makeThumbnail } from "./thumbnails";
import { useNotice } from "./ui";
import type { useBatch } from "./useBatch";

/** One file's upload, or a batch's: files and done count its files, sent and size its bytes (#323). */
export interface Upload {
  name: string;
  sent: number;
  size: number;
  left: number;
  files?: number;
  done?: number;
}

/** A folder's ID as the Gateway takes it for a parent: "" for the root. */
export const parentID = (id: string) => (id === "root" ? "" : id);

const folderPath = (file: File) => file.webkitRelativePath.split("/").slice(0, -1);

async function notHere(here: Session, folderID: string, secureHere: boolean, files: File[]): Promise<File[]> {
  const parent = parentID(folderID);
  const there = alreadyThere(here);
  const find = folderFinder(here);
  const overhead = secureHere ? 96 : 32;
  const left: File[] = [];
  for (const file of files) {
    const into = await find(parent, folderPath(file));
    const at = into || "root";
    if (into === null || !((await there(at, file.name, file.size)) || (await there(at, file.name, protectedSize(file.size, overhead))))) left.push(file);
  }
  return left;
}

function tallied(files: File[], storedSize: (file: File) => number, setUpload: (upload: Upload) => void) {
  const total = files.reduce((sum, file) => sum + storedSize(file), 0);
  const inFlight = new Map<File, number>();
  let finished = 0;
  let done = 0;
  const show = () => {
    let sent = finished;
    for (const bytes of inFlight.values()) sent += bytes;
    setUpload(files.length === 1 ? { name: files[0].name, sent, size: total, left: 1 } : { name: "", sent, size: total, left: files.length - done, files: files.length, done });
  };
  const finish = (file: File) => (inFlight.delete(file), (finished += storedSize(file)), done++, show());
  return { show, inFlight, finish, done: () => done };
}

/**
 * Uploads into the open folder: the files picked or captured (pending),
 * those of them not already here (fresh, null while checking), the pickers,
 * and the upload under way, which stopper cancels (#325).
 */
export function useUploads(session: Session, here: Session, folderID: string, secureHere: boolean, batch: Pick<ReturnType<typeof useBatch>, "each" | "setFull">) {
  const [pending, setPending] = useState<File[] | null>(null);
  const [fresh, setFresh] = useState<File[] | null>(null);
  const [preparing, setPreparing] = useState(false);
  const [upload, setUpload] = useState<Upload | null>(null);
  const [stopping, setStopping] = useState(false);
  const stopper = useRef<AbortController | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const folderPicker = useRef<HTMLInputElement>(null);
  const notice = useNotice();
  const { each, setFull } = batch;

  useEffect(() => folderPicker.current?.setAttribute("webkitdirectory", ""), []);
  useEffect(() => {
    const inputs = [picker.current, folderPicker.current].filter((input) => input !== null);
    const cancelled = () => setPreparing(false);
    inputs.forEach((input) => input.addEventListener("cancel", cancelled));
    return () => inputs.forEach((input) => input.removeEventListener("cancel", cancelled));
  }, []);

  const check = useEffectEvent((files: File[]) => notHere(here, folderID, secureHere, files));
  useEffect(() => {
    setFresh(null);
    if (!pending) return;
    let gone = false;
    check(pending).then(
      (files) => gone || setFresh(files),
      () => gone || setFresh(pending),
    );
    return () => void (gone = true);
  }, [pending]);

  async function uploadFiles(files: File[], password?: string) {
    const parent = parentID(folderID);
    const there = alreadyThere(here);
    const folders = folderMaker(here);
    const storedSize = (file: File) => (password ? protectedSize(file.size, secureHere ? 96 : 32) : file.size);
    const tally = tallied(files, storedSize, setUpload);
    const { show, inFlight, finish } = tally;
    let skipped = 0;
    const stop = (stopper.current = new AbortController());
    show();
    await each(files, ["replace", "keep_both", "skip"], async (file, onClash) => {
      const stored = storedSize(file);
      const path = folderPath(file);
      const into = path.length ? await folders(parent, path) : parent;
      if (await there(into || "root", file.name, stored)) {
        skipped++;
        return finish(file);
      }
      const protection = password ? await protect(session, password, secureHere) : undefined;
      const size = protection ? protectedSize(file.size, overheadOf(protection.header)) : file.size;
      inFlight.set(file, 0);
      const thumbnail = protection ? undefined : await makeThumbnail(file);
      const created = await here.upload(
        file,
        { parent: into, name: file.name, size, on_clash: onClash, protected: !!protection, thumbnail },
        (sent, waiting) => (setFull(!!waiting), inFlight.set(file, sent), show()),
        protection,
        stop.signal,
      );
      if (created.conflict) notice({ text: `${file.name} changed elsewhere, so it was saved as a Conflict Copy.` });
      finish(file);
    }, { pace: { ...UPLOAD_PACE, weight: (file) => Math.min(storedSize(file), UPLOAD_PART_SIZE) }, signal: stop.signal });
    stopper.current = null;
    setStopping(false);
    setFull(false);
    setUpload(null);
    const done = tally.done();
    if (stop.signal.aborted) notice({ text: done ? `Upload stopped. ${done === 1 ? "1 file is" : `${done.toLocaleString()} files are`} here; pick the same files to carry on.` : "Upload stopped." });
    if (skipped) notice({ text: `Skipped ${skipped === 1 ? "1 file" : `${skipped} files`} already here with the same name and size.` });
  }

  return { pending, setPending, fresh, preparing, setPreparing, upload, setUpload, stopping, setStopping, stopper, picker, folderPicker, uploadFiles };
}

/** The uploads on screen, as useUploads gives them. */
export type Uploads = ReturnType<typeof useUploads>;
