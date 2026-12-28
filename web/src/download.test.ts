// A bulk Download is one zip of decrypted Sources, read a part at a time (#288).
import { makeZip } from "client-zip";
import { describe, expect, it } from "vitest";
import type { Source } from "./crypto/keepsafe";
import { sourceStream } from "./download";

/** A Source over bytes that records every range read from it. */
function source(bytes: Uint8Array, reads: [number, number][] = []): Source {
  return {
    size: bytes.length,
    slice: (start, end) => ({ arrayBuffer: async () => (reads.push([start, end]), bytes.slice(start, end).buffer) }),
  };
}

/** The names and contents of a stored (uncompressed) zip, read through its central directory. */
function unzip(zip: Uint8Array): Map<string, Uint8Array> {
  const view = new DataView(zip.buffer, zip.byteOffset, zip.byteLength);
  let end = zip.length - 22;
  while (view.getUint32(end, true) !== 0x06054b50) end--;
  const files = new Map<string, Uint8Array>();
  for (let at = view.getUint32(end + 16, true), n = view.getUint16(end + 10, true); n > 0; n--) {
    const size = view.getUint32(at + 20, true);
    const nameLength = view.getUint16(at + 28, true);
    const skip = nameLength + view.getUint16(at + 30, true) + view.getUint16(at + 32, true);
    const local = view.getUint32(at + 42, true);
    const name = new TextDecoder().decode(zip.subarray(at + 46, at + 46 + nameLength));
    const data = local + 30 + view.getUint16(local + 26, true) + view.getUint16(local + 28, true);
    files.set(name, zip.slice(data, data + size));
    at += 46 + skip;
  }
  return files;
}

describe("sourceStream", () => {
  it("reads a Source 8 MiB at a time, only as it is pulled", async () => {
    const reads: [number, number][] = [];
    const reader = sourceStream(source(new Uint8Array((8 << 20) + 5), reads)).getReader();
    expect(reads).toEqual([]);
    await reader.read();
    expect(reads).toEqual([[0, 8 << 20]]);
    await reader.read();
    expect(reads).toEqual([
      [0, 8 << 20],
      [8 << 20, (8 << 20) + 5],
    ]);
    expect((await reader.read()).done).toBe(true);
  });
});

describe("a bulk Download's zip", () => {
  it("holds each file under its name with its bytes", async () => {
    const photo = crypto.getRandomValues(new Uint8Array(60_000));
    const note = new TextEncoder().encode("Alibag, Dec 28");
    async function* files() {
      yield { name: "IMG_7807.HEIC", input: sourceStream(source(photo)), size: photo.length };
      yield { name: "note.txt", input: sourceStream(source(note)), size: note.length };
    }
    const zip = new Uint8Array(await new Response(makeZip(files())).arrayBuffer());
    expect(unzip(zip)).toEqual(
      new Map([
        ["IMG_7807.HEIC", photo],
        ["note.txt", note],
      ]),
    );
  });
});
