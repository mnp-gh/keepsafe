import { describe, expect, it } from "vitest";
import { formatSpeed } from "./ui";

describe("formatSpeed", () => {
  it.each([
    [2.4 * 2 ** 20, "2.4 MB/s"],
    [12 * 2 ** 20, "12 MB/s"],
    [0.6 * 2 ** 20, "0.6 MB/s"],
    [0.1 * 2 ** 20, "0.1 MB/s"],
    [40 * 2 ** 10, "40 KB/s"],
    [10, "1 KB/s"],
  ])("shows %d bytes a second as %s", (bytes, shown) => {
    expect(formatSpeed(bytes)).toBe(shown);
  });
});
