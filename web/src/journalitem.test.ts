import { describe, expect, it } from "vitest";
import type { Account, Movement } from "./gateway";
import { journalChoice } from "./JournalItem";

const account = (id: string, more: Partial<Account> = {}): Account => ({ id, journal: false, room: 1, state: "ok", ...more });
const a = account("a", { journal: true });
const b = account("b", { journal: true });
const c = account("c");

describe("journalChoice (#554)", () => {
  it("offers an ordinary account and Telegram, but not a draining, archive or failing one", () => {
    expect(journalChoice([a, b, c], [], c)).toBe("keep");
    expect(journalChoice([a, b], [], account(""))).toBe("keep");
    for (const more of [{ draining: true }, { archive: true }, { state: "error: x" }]) expect(journalChoice([a, b, c], [], account("c", more))).toBe("none");
  });
  it("stops only while two others keep it, even on a failing account, and always while its copy is still being made", () => {
    expect(journalChoice([a, b], [], a)).toBe("last");
    const failing = account("c", { journal: true, state: "error: x" });
    expect(journalChoice([a, b, failing], [], failing)).toBe("stop");
    expect(journalChoice([a, b, c], [], account("c", { journal_wanted: true }))).toBe("stop");
  });
  it("offers nothing until the Journal has left Telegram's Journal Store", () => {
    const moving: Movement[] = [{ kind: "journal", space: "", from: [""], to: null, files: 0, bytes: 0 }];
    expect(journalChoice([a, b, c], moving, c)).toBe("none");
  });
});
