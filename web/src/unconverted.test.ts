import { describe, expect, it } from "vitest";
import { unconverted } from "./gateway";

describe("unconverted", () => {
  const offered = [{ data: 4, parity: 2 }, { data: 6, parity: 3 }, { copies: 1 }];
  it("is what converting to the space's own protection would convert", () => {
    expect(unconverted({ scheme: { data: 6, parity: 3, copies: 0 }, offered, convertBytes: [0, 7, 9] })).toBe(7);
    expect(unconverted({ scheme: { copies: 1 }, offered, convertBytes: [0, 7, 9] })).toBe(9);
  });
  it("is nothing where the Gateway gives no figures", () => {
    expect(unconverted({ scheme: { data: 4, parity: 2 }, offered: [], convertBytes: [] })).toBe(0);
  });
});
