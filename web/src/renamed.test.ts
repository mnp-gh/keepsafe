import { describe, expect, it } from "vitest";
import { carryOverOldKeys } from "./renamed";

function memoryStorage(entries: Record<string, string>): Storage {
  const map = new Map(Object.entries(entries));
  return {
    get length() {
      return map.size;
    },
    key: (i) => [...map.keys()][i] ?? null,
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => void map.set(k, v),
    removeItem: (k) => void map.delete(k),
    clear: () => map.clear(),
  };
}

describe("carryOverOldKeys", () => {
  it("moves keepsafe.* keys to obsignet.* and keeps others", () => {
    const s = memoryStorage({ "keepsafe.pin.unlock": "u", "keepsafe.passkey.declined": "1", other: "x" });
    carryOverOldKeys(s);
    expect(s.getItem("obsignet.pin.unlock")).toBe("u");
    expect(s.getItem("obsignet.passkey.declined")).toBe("1");
    expect(s.getItem("keepsafe.pin.unlock")).toBeNull();
    expect(s.getItem("other")).toBe("x");
  });

  it("never overwrites a key already under the new name", () => {
    const s = memoryStorage({ "keepsafe.pin.transport": "old", "obsignet.pin.transport": "new" });
    carryOverOldKeys(s);
    expect(s.getItem("obsignet.pin.transport")).toBe("new");
    expect(s.getItem("keepsafe.pin.transport")).toBeNull();
  });
});
