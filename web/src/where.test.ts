import { describe, expect, it } from "vitest";
import type { Account } from "./gateway";
import { everyAccount, tooFew, whereAccounts } from "./WhereSheet";

const account = (id: string, more: Partial<Account> = {}): Account => ({ id, journal: false, room: 1, state: "ok", ...more });
const ids = (accounts: Account[]) => accounts.map((each) => each.id);

describe("whereAccounts", () => {
  const all = [account("a"), account("", { draining: true, left: 5 }), account("b", { draining: true, left: 0 }), account("c", { archive: true }), account("d", { removed: true })];
  it("lists the accounts that can take files, Telegram among them, never the archive or a removed one", () => {
    expect(ids(whereAccounts([account("a"), account(""), ...all.slice(3)], []))).toEqual(["a", ""]);
  });
  it("hides a draining account unless it is checked and not yet empty", () => {
    expect(ids(whereAccounts(all, []))).toEqual(["a"]);
    expect(ids(whereAccounts(all, ["", "b"]))).toEqual(["a", ""]);
  });
  it("lists only the Compartment's accounts when it chose some", () => {
    expect(ids(whereAccounts([account("a"), account("e")], [], ["e"]))).toEqual(["e"]);
    expect(ids(whereAccounts([account("a"), account("e")], [], []))).toEqual(["a", "e"]);
  });
});

describe("everyAccount (#655)", () => {
  const all = [account("a"), account(""), account("b")];
  it("is none ticked, or all of them, and not some", () => {
    expect(everyAccount(all, [])).toBe(true);
    expect(everyAccount(all, ["b", "a", ""])).toBe(true);
    expect(everyAccount(all, ["a", "b"])).toBe(false);
  });
});

describe("tooFew (#614)", () => {
  const all = [account("a"), account("b"), account("c"), account("d", { draining: true, left: 5 })];
  const coded = { data: 4, parity: 2 };
  it("says how many the scheme needs, leaving out a draining one", () => {
    expect(tooFew(coded, all, ["a", "b", "d"])).toBe("4+2 needs 3 accounts, you chose 2. Some files may not move there.");
    expect(tooFew({ data: 4, parity: 1 }, all, ["a", "b", "c"])).toBe("4+1 needs 5 accounts, you chose 3. Some files may not move there.");
  });
  it("is quiet with enough, with none checked, and under One copy", () => {
    expect(tooFew(coded, all, ["a", "b", "c"])).toBe("");
    expect(tooFew(coded, all, [])).toBe("");
    expect(tooFew({ copies: 1 }, all, ["a"])).toBe("");
    expect(tooFew(undefined, all, ["a"])).toBe("");
  });
});
