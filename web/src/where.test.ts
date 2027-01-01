import { describe, expect, it } from "vitest";
import type { Account } from "./gateway";
import { whereAccounts } from "./WhereSheet";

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
