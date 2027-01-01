import { useState } from "react";
import { makeZip } from "client-zip";
import type { Source } from "./crypto/obsignet";
import { children } from "./api";
import { downloadStream, sourceStream } from "./download";
import type { Entry, Session } from "./gateway";
import { explain, useNotice } from "./ui";
import { storedOf } from "./protection";
import type { Passwords } from "./usePasswords";
import { partName, zipParts, type ZipItem } from "./zipParts";

/** A download under way: the file being read, how many of total are done, and which zip part when there are several. */
export interface Downloading {
  name: string;
  done: number;
  total: number;
  part?: string;
}

async function gather(here: Session, entries: Entry[], prefix = ""): Promise<ZipItem<Entry>[]> {
  const items: ZipItem<Entry>[] = [];
  for (const entry of entries) {
    if (!entry.folder) {
      items.push({ path: prefix + entry.name, size: entry.size, of: entry });
      continue;
    }
    items.push({ path: `${prefix}${entry.name}/`, of: entry });
    items.push(...(await gather(here, (await children(here, entry.id)).entries, `${prefix}${entry.name}/`)));
  }
  return items;
}

/**
 * Saves entries, folders with everything in them, as zips named after base:
 * one, or parts of at most 4 GB that each open on their own (#332). Files
 * are read one at a time; a protected one asks for its File Password, unless
 * every protected one is being skipped. gathering is true while the folders
 * are listed.
 */
export function useDownloads(here: Session, readable: Passwords["readable"]) {
  const [downloading, setDownloading] = useState<Downloading | null>(null);
  const [gathering, setGathering] = useState(false);
  const notice = useNotice();

  async function downloadAll(entries: Entry[], base: string) {
    setGathering(true);
    let items: ZipItem<Entry>[];
    try {
      items = await gather(here, entries);
    } catch (err) {
      notice({ text: `${base}: ${explain(err)}` });
      return;
    } finally {
      setGathering(false);
    }
    const parts = zipParts(items);
    const total = items.filter((item) => item.size !== undefined).length;
    const leftOut: string[] = [];
    let skipping = false;
    let done = 0;
    for (const [i, part] of parts.entries()) {
      const zip = partName(base, i + 1, parts.length);
      async function* zipped() {
        for (const item of part) {
          const entry = item.of;
          if (!entry) continue;
          if (item.size === undefined || entry.folder) {
            yield { name: item.path, lastModified: entry.modified ? new Date(entry.modified) : new Date() };
            continue;
          }
          setDownloading({ name: entry.name, done, total, part: parts.length > 1 ? `part ${i + 1} of ${parts.length}` : undefined });
          done++;
          if (entry.protected && skipping) {
            leftOut.push(item.path);
            continue;
          }
          let source: Source | null;
          try {
            source = await readable(storedOf(entry), entry.protected, entry.name, () => (skipping = true));
          } catch (err) {
            notice({ text: `${entry.name}: ${explain(err)}` });
            continue;
          }
          if (!source) leftOut.push(item.path);
          else yield { name: item.path, input: sourceStream(source), size: source.size, lastModified: entry.modified && new Date(entry.modified) };
        }
      }
      try {
        await downloadStream(makeZip(zipped()), zip);
      } catch (err) {
        notice({ text: `${zip}: ${explain(err)}` });
        break;
      }
    }
    setDownloading(null);
    if (leftOut.length) notice({ text: `Left out without their File Password: ${leftOut.length > 5 ? `${leftOut.slice(0, 5).join(", ")} and ${leftOut.length - 5} more` : leftOut.join(", ")}` });
  }

  return { downloading, gathering, downloadAll };
}
