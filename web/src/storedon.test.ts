import { describe, expect, it } from "vitest";
import { accountLabel, fileState, keptLines, namesOf, sameLogin, storedOn } from "./gateway";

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

describe("account names", () => {
  it("labels IDs by name, falling back to the ID and to Telegram", () => {
    const names = namesOf([
      { id: "gdrive-3", name: "Photos", journal: false, room: 0, state: "ok" },
      { id: "gdrive-1", journal: false, room: 0, state: "ok" },
    ]);
    expect([names("gdrive-3"), names("gdrive-1"), names(""), names("gone")]).toEqual(["Photos", "gdrive-1", "Telegram", "gone"]);
    expect(storedOn({ "gdrive-3": { bytes: 7, copies: 1 } }, true, size, names)).toEqual(["Photos · a copy · 7 B"]);
    expect(accountLabel({ id: "", name: "Saved" })).toBe("Saved");
  });
});

describe("sameLogin", () => {
  it("names the other listed accounts of the same type on the same login", () => {
    const accounts = [
      { id: "gdrive-1", type: "drive", email: "me@example.com", journal: false, room: 0, state: "ok" },
      { id: "gdrive-2", type: "drive", name: "Photos", email: "Me@example.com", journal: false, room: 0, state: "ok" },
      { id: "gdrive-3", type: "drive", email: "me@example.com", removed: true, journal: false, room: 0, state: "ok" },
      { id: "gdrive-4", type: "drive", email: "you@example.com", journal: false, room: 0, state: "ok" },
      { id: "gdrive-5", type: "drive", journal: false, room: 0, state: "ok" },
      { id: "koofr-1", type: "koofr", email: "me@example.com", journal: false, room: 0, state: "ok" },
    ];
    expect(accounts.map((account) => sameLogin(accounts, account))).toEqual([["Photos"], ["gdrive-1"], [], [], [], []]);
  });
});

describe("fileState and keptLines (#662)", () => {
  const coded = { data: 4, parity: 2 };
  it("is less protected only once Stored", () => {
    expect(fileState({ state: "stored" })).toBe("stored");
    expect(fileState({ state: "stored", less_protected: true })).toBe("less");
    expect(fileState({ state: "staged", less_protected: true })).toBe("staged");
  });
  it("says what can be lost when kept as chosen", () => {
    expect(keptLines({ held: {}, kept: [coded], chosen: coded }, false)).toEqual(["4+2: any 2 accounts can be lost"]);
    expect(keptLines({ held: {}, kept: [{ copies: 3 }], chosen: { copies: 3 } }, false)).toEqual(["3 copies: any 2 accounts can be lost"]);
    expect(keptLines({ held: {}, kept: [{ copies: 1 }], chosen: { copies: 1 } }, false)).toEqual(["One copy: losing its account loses the file"]);
  });
  it("says what is missing when less protected, and promises nothing", () => {
    expect(keptLines({ held: {}, kept: [{ copies: 1 }], chosen: coded }, true)).toEqual(["Now: One copy", "Chosen: 4+2"]);
    expect(keptLines({ held: {}, kept: [coded], chosen: coded }, true)).toEqual(["Now: 4+2", "Part of it shares an account, or is on one being drained or removed"]);
  });
});
