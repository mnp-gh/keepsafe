// A big download comes as zips of at most 4 GB each (#332): each opens on
// its own, and no file is ever cut across two.

/** A part's limit: under 4 GiB with room to spare, so FAT32 and every unzip tool take it. */
export const PART_LIMIT = 4_000_000_000;

/** One thing in a zip: a folder (path ends in "/") or a file of size bytes. */
export interface ZipItem<T> {
  path: string;
  size?: number; // a file's; none for a folder
  of?: T; // what to read it from
}

/** Room a zip takes for an item besides its bytes: its local and central headers, Zip64 included. */
const overhead = (item: ZipItem<unknown>) => 200 + 2 * new TextEncoder().encode(item.path).length;

/**
 * Splits items, in order, into parts of at most limit bytes. A part closes
 * before a file that wouldn't fit, and a file bigger than limit gets a part
 * to itself; folders go with what follows them.
 */
export function zipParts<T>(items: ZipItem<T>[], limit = PART_LIMIT): ZipItem<T>[][] {
  const parts: ZipItem<T>[][] = [[]];
  let used = 0;
  for (const item of items) {
    const weight = (item.size ?? 0) + overhead(item);
    const part = parts.at(-1)!;
    if (item.size !== undefined && part.some((each) => each.size !== undefined) && used + weight > limit) {
      parts.push([item]);
      used = weight;
    } else {
      part.push(item);
      used += weight;
    }
  }
  return parts;
}

/** The name of part i (from 1) of count, for a download called base. */
export const partName = (base: string, i: number, count: number) => (count === 1 ? `${base}.zip` : `${base} (part ${i} of ${count}).zip`);
