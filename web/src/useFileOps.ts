import { useState } from "react";
import { overheadOf, protectedSize, type Source } from "./crypto/obsignet";
import { download } from "./download";
import type { Entry, FileEntry, Protection, Session } from "./gateway";
import { protect, storedOf, type Stored } from "./protection";
import { mediaType } from "./thumbnails";
import { explain, useNotice } from "./ui";
import type { Each } from "./batch";
import type { Passwords } from "./usePasswords";
import type { Upload } from "./useUploads";

/** What rows and sheets can ask of the Drive for a file. */
export interface FileOps {
  /** Opens a Version: media plays, anything else downloads; save always downloads. */
  open: (stored: Stored, isProtected: boolean, name: string, save?: boolean) => void;
  /** Adds, changes or removes a file's File Password, saving a new Version. */
  password: (entry: FileEntry, change: "add" | "change" | "remove") => void;
  /** Downloads entries, folders with everything in them, as zips (#332). */
  downloadAll: (entries: Entry[], base: string) => void;
}

/** The media open in the Player; media and at are the folder's media and its place in them, when opened from a folder. */
export interface Playing {
  name: string;
  type: string;
  source: Source;
  media: FileEntry[];
  at: number;
}

/** What useFileOps needs from the rest of the Drive. */
export interface FileOpsDeps {
  session: Session;
  here: Session;
  secureHere: boolean;
  listed: Entry[] | undefined;
  passwords: Passwords;
  each: Each;
  setUpload: (upload: Upload | null | ((upload: Upload | null) => Upload | null)) => void;
  downloadAll: FileOps["downloadAll"];
}

/** The Drive's FileOps, and the media they opened in the Player. */
export function useFileOps({ session, here, secureHere, listed, passwords, each, setUpload, downloadAll }: FileOpsDeps) {
  const [playing, setPlaying] = useState<Playing | null>(null);
  const notice = useNotice();
  const { readable, askPassword } = passwords;

  async function open(stored: Stored, isProtected: boolean, name: string, save = false) {
    try {
      const source = await readable(stored, isProtected, name);
      if (!source) return;
      const type = !save && mediaType(name);
      if (type) {
        const media = (listed ?? []).filter((entry): entry is FileEntry => !entry.folder && !!mediaType(entry.name));
        const at = media.findIndex((entry) => entry.id === stored.entry && entry.version === stored.version);
        return setPlaying(at < 0 ? { name, type, source, media: [], at: 0 } : { name, type, source, media, at });
      }
      notice({ text: `Downloading ${name}…` });
      await download(source, name);
    } catch (err) {
      notice({ text: `${name}: ${explain(err)}` });
    }
  }

  async function password(entry: FileEntry, change: "add" | "change" | "remove") {
    try {
      const stored = storedOf(entry);
      const source = await readable(stored, entry.protected, entry.name);
      if (!source) return;
      let protection: Protection | undefined;
      if (change !== "remove") {
        const given = await askPassword("set", entry.name);
        if (!given) return;
        protection = await protect(session, given, secureHere);
      }
      const size = protection ? protectedSize(source.size, overheadOf(protection.header)) : source.size;
      await each([entry], [], async () => {
        setUpload({ name: entry.name, sent: 0, size, left: 1 });
        const created = await here.upload(
          source,
          { parent: "", name: entry.name, size, entry: entry.id, base: entry.version, on_clash: "", protected: !!protection },
          (sent) => setUpload((upload) => upload && { ...upload, sent }),
          protection,
        );
        notice({
          text: created.conflict
            ? `${entry.name} changed elsewhere, so this was saved as a Conflict Copy.`
            : `${entry.name} ${change === "remove" ? "no longer has a File Password" : "is protected"}. Earlier Versions keep their old protection for 30 days.`,
        });
      });
    } catch (err) {
      notice({ text: `${entry.name}: ${explain(err)}` });
    } finally {
      setUpload(null);
    }
  }

  const ops: FileOps = { open, downloadAll: (entries, base) => downloadAll(entries, base), password };
  return { ops, playing, setPlaying };
}
