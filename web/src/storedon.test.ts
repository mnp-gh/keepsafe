import { describe, expect, it } from "vitest";
import { storedOn } from "./gateway";

const size = (bytes: number) => `${bytes} B`;

describe("storedOn", () => {
  it("lists a folder's accounts, most first, Telegram by name", () => {
    expect(storedOn({ "gdrive-2": { bytes: 5, pieces: 3 }, "": { bytes: 9, copies: 1 }, "gdrive-4": { bytes: 5, pieces: 2 } }, false, size)).toEqual([
      "Telegram · 9 B",
      "gdrive-2 · 5 B",
      "gdrive-4 · 5 B",
    ]);
  });
  it("says what each account holds of a file", () => {
    expect(storedOn({ "gdrive-1": { bytes: 20, pieces: 2 }, "gdrive-3": { bytes: 10, pieces: 1 } }, true, size)).toEqual(["gdrive-1 · 2 pieces · 20 B", "gdrive-3 · 1 piece · 10 B"]);
    expect(storedOn({ "gdrive-3": { bytes: 7, copies: 1 } }, true, size)).toEqual(["gdrive-3 · a copy · 7 B"]);
  });
  it("says when nothing is stored", () => {
    expect(storedOn({}, true, size)).toEqual(["Not on the accounts yet"]);
    expect(storedOn({}, false, size)).toEqual(["Nothing stored yet"]);
  });
});
