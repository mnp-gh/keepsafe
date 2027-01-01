import { describe, expect, it } from "vitest";
import { spread, survivesNow } from "./gateway";

describe("spread (#465)", () => {
  const scheme = (data: number, parity: number) => ({ data, parity });
  it("survives its parity with an account per piece", () => {
    expect(spread(scheme(4, 2), 5, true)).toEqual({ lost: 2, short: 0, copies: false });
  });
  it("survives fewer losses with pieces doubled up", () => {
    expect(spread(scheme(6, 3), 5, true)).toEqual({ lost: 1, short: 3, copies: false });
    expect(spread(scheme(8, 3), 5, true)).toEqual({ lost: 1, short: 5, copies: false });
    expect(survivesNow(scheme(6, 2), 5, true)).toBe("Any 1 account can be lost for now, 2 with 2 more accounts");
  });
  it("falls back to copies with too few accounts even doubled", () => {
    expect(spread(scheme(6, 2), 2, true)).toEqual({ lost: 0, short: 5, copies: true });
    expect(survivesNow(scheme(6, 2), 2, true)).toBe("Kept as copies until 5 more accounts have room");
  });
});
