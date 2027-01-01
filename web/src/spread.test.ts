import { describe, expect, it } from "vitest";
import { movedBy, spread, survivesNow } from "./gateway";

describe("spread (#465)", () => {
  const scheme = (data: number, parity: number) => ({ data, parity });
  it("survives its parity with an account per piece", () => {
    expect(spread(scheme(4, 2), 6)).toEqual({ lost: 2, short: 0, copies: false });
  });
  it("survives fewer losses with pieces doubled up", () => {
    expect(spread(scheme(6, 3), 6)).toEqual({ lost: 1, short: 3, copies: false });
    expect(spread(scheme(8, 3), 6)).toEqual({ lost: 1, short: 5, copies: false });
    expect(survivesNow(scheme(6, 2), 6)).toBe("Any 1 account can be lost for now, 2 with 2 more accounts");
  });
  it("falls back to copies with too few accounts even doubled", () => {
    expect(spread(scheme(6, 2), 3)).toEqual({ lost: 0, short: 5, copies: true });
    expect(survivesNow(scheme(6, 2), 3)).toBe("Kept as copies until 5 more accounts have room");
  });
});

describe("movedBy (#543)", () => {
  it("swaps with the neighbour, and stays put at either end", () => {
    expect(movedBy(["a", "b", "c"], 2, -1)).toEqual(["a", "c", "b"]);
    expect(movedBy(["a", "b", "c"], 0, 1)).toEqual(["b", "a", "c"]);
    expect(movedBy(["a", "b", "c"], 0, -1)).toEqual(["a", "b", "c"]);
    expect(movedBy(["a", "b", "c"], 2, 1)).toEqual(["a", "b", "c"]);
  });
});
