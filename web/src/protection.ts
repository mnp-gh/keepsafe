// Reading a Version's plaintext by range, through its File Password layer if
// it has one, and the File Passwords entered this session. They live in
// this module's memory only, never in browser storage, and go with the tab.
import { PROTECT_HEADER_SIZE, overheadOf, plaintextSize, protectedRange, type Source } from "./crypto/obsignet";
import type { FileEntry, Protection, Session } from "./gateway";

/** A protected file's first sealed segment, in either suite: 64 KiB and at most 96 bytes. */
const FIRST_SEGMENT_MAX = (64 << 10) + 96;

/** File Passwords that opened a file this session, tried first on the next one. */
const remembered: string[] = [];

/** A Version as it is stored: its ID and its stored size. */
export interface Stored {
  entry: string;
  version: string;
  size: number;
}

/** A file's newest Version as it is stored. */
export function storedOf(entry: FileEntry): Stored {
  return { entry: entry.id, version: entry.version, size: entry.size };
}

/** Reads [start, end) of a Version as stored, in as many requests as it takes. */
async function readStored(session: Session, stored: Stored, start: number, end: number, forThumbnail = false): Promise<Uint8Array<ArrayBuffer>> {
  const out = new Uint8Array(end - start);
  for (let filled = 0; filled < out.length; ) {
    const { data } = await session.read(stored.entry, stored.version, start + filled, end, forThumbnail);
    if (!data.length) throw new Error("obsignet: the Gateway sent an empty range");
    out.set(data, filled);
    filled += data.length;
  }
  return out;
}

/** An unprotected Version's plaintext read only to make its thumbnail, which isn't an open (#548). */
export function forThumbnail(session: Session, stored: Stored): Source {
  return { size: stored.size, slice: (start, end) => ({ arrayBuffer: async () => (await readStored(session, stored, start, end, true)).buffer }) };
}

/** The Version's plaintext, as a Source that reads any range of it. */
export function plaintext(session: Session, stored: Stored, protection?: Protection): Source {
  if (!protection) return { size: stored.size, slice: (start, end) => ({ arrayBuffer: async () => (await readStored(session, stored, start, end)).buffer }) };
  const overhead = overheadOf(protection.header);
  const size = plaintextSize(stored.size, overhead);
  return {
    size,
    slice: (start, end) => ({
      arrayBuffer: async () => {
        end = Math.min(end, size);
        if (end <= start) return new ArrayBuffer(0);
        const range = protectedRange(start, end, size, overhead);
        const sealed = await readStored(session, stored, range.from, range.to);
        const opened = await session.crypto.openProtected(protection.key, protection.header, range.firstSegment, sealed, range.final);
        return opened.slice(range.skip, range.skip + end - start).buffer;
      },
    }),
  };
}

/** Whether password opens the file whose header and first segment are given. */
async function tryPassword(session: Session, password: string, header: Uint8Array, first: Uint8Array, final: boolean): Promise<Protection | null> {
  try {
    const key = await session.crypto.protectedKey(password, header);
    await session.crypto.openProtected(key, header, 0, first, final);
    return { header, key };
  } catch {
    return null;
  }
}

/**
 * The key to a protected Version: from a password remembered this session,
 * or else from ask, which is told whether the last try was wrong and
 * answers null to give up.
 */
export async function unlockFile(session: Session, stored: Stored, ask: (wrong: boolean) => Promise<string | null>): Promise<Protection | null> {
  const start = await readStored(session, stored, 0, Math.min(stored.size, PROTECT_HEADER_SIZE + FIRST_SEGMENT_MAX));
  const header = start.slice(0, PROTECT_HEADER_SIZE);
  const sealedSegment = (64 << 10) + overheadOf(header);
  const first = start.slice(PROTECT_HEADER_SIZE, PROTECT_HEADER_SIZE + sealedSegment);
  const final = stored.size <= PROTECT_HEADER_SIZE + sealedSegment;
  for (const password of remembered) {
    const protection = await tryPassword(session, password, header, first, final);
    if (protection) return protection;
  }
  for (let wrong = false; ; wrong = true) {
    const password = await ask(wrong);
    if (password === null) return null;
    const protection = await tryPassword(session, password, header, first, final);
    if (protection) {
      remember(password);
      return protection;
    }
  }
}

export function remember(password: string) {
  if (!remembered.includes(password)) remembered.push(password);
}

/** A new File Password's protection for a file about to be uploaded; secure in a secure Compartment (#250). */
export async function protect(session: Session, password: string, secure: boolean): Promise<Protection> {
  const header = await session.crypto.newProtectedHeader(secure);
  const protection = { header, key: await session.crypto.protectedKey(password, header) };
  remember(password);
  return protection;
}
