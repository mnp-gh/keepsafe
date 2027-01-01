import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { copyEntry, restoreEntries, trashEntries } from "./api";
import type { Each } from "./batch";
import type { Compartment, Entry, LeftAlone, Session } from "./gateway";
import { explain, useNotice } from "./ui";
import { parentID } from "./useUploads";

function stayed(entries: Entry[], failed: LeftAlone["failed"]): string {
  if (!failed.length) return "";
  const status = { not_found: 404, forbidden: 403, refused: 409 }[failed[0].error];
  const who = failed.length === 1 ? (entries.find((entry) => entry.id === failed[0].entry)?.name ?? "1 item") : `${failed.length} items`;
  return `${who} stayed: ${explain({ status })}`;
}

/** Where a copy goes: a space, none for the drive, and a folder in it. */
export interface CopyTarget {
  space?: string;
  name: string;
  folder: string;
}

/**
 * Changes to several entries at once: remove moves them to the Trash in one
 * request, each one it can, with Undo (#287), counting them in trashing while
 * it works; copyTo copies them into a folder of another space, in the
 * background, in suite 2 when either space is secure (#310).
 */
export function useChanges(session: Session, here: Session, space: string | undefined, secureHere: boolean, spaces: Compartment[] | undefined, each: Each) {
  const [trashing, setTrashing] = useState(0);
  const client = useQueryClient();
  const notice = useNotice();
  const refresh = () => client.invalidateQueries();

  const undo = (moved: Entry[]) => () =>
    restoreEntries(
      here,
      moved.map((entry) => entry.id),
    )
      .then(
        (answer) => answer.failed.length && notice({ text: stayed(moved, answer.failed) }),
        (err) => notice({ text: explain(err) }),
      )
      .finally(refresh);

  async function remove(entries: Entry[]) {
    setTrashing(entries.length);
    try {
      const { failed } = await trashEntries(here, entries.map((entry) => entry.id));
      const moved = entries.filter((entry) => !failed.some((left) => left.entry === entry.id));
      const text = [moved.length > 0 && (moved.length === 1 ? `${moved[0].name} moved to Trash.` : `${moved.length} items moved to Trash.`), stayed(entries, failed)];
      notice({ text: text.filter(Boolean).join(" "), action: moved.length ? { label: "Undo", run: undo(moved) } : undefined });
    } catch (err) {
      notice({ text: explain(err) });
    } finally {
      setTrashing(0);
      void refresh();
    }
  }

  async function copyTo(entries: Entry[], target: CopyTarget) {
    let started = 0;
    const leftOut: string[] = [];
    await each(entries, ["keep_both", "skip"], async (entry, onClash) => {
      const secure = secureHere || !!spaces?.find((each) => each.id === target.space)?.secure;
      const copied = await copyEntry(session.in(undefined, secure), { compartment: space ?? "", entry: entry.id }, { compartment: target.space ?? "", parent: parentID(target.folder) }, onClash);
      leftOut.push(...copied.left_out);
      if (!copied.skipped) started++;
    }, { working: `Copying ${entries.length === 1 ? entries[0].name : `${entries.length.toLocaleString()} items`} to ${target.name}…` });
    if (!started) return;
    const what = entries.length === 1 ? entries[0].name : `${started} items`;
    notice({
      text: `Copying ${what} to ${target.name} in the background.${leftOut.length ? ` ${leftOut.length === 1 ? "1 file was" : `${leftOut.length} files were`} left out: not Stored yet.` : ""}`,
    });
  }

  return { trashing, remove, copyTo };
}
