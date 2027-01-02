import { describe, expect, it } from "vitest";
import { megabytes } from "./Speed";

describe("megabytes (#615)", () => {
  it("gives one decimal under 10 MB/s, none above, and nothing when too slow to show", () => {
    expect(megabytes(0.3 * 2 ** 20)).toBe("0.3 MB/s");
    expect(megabytes(2 * 2 ** 20)).toBe("2 MB/s");
    expect(megabytes(12.4 * 2 ** 20)).toBe("12 MB/s");
    expect(megabytes(0.04 * 2 ** 20)).toBe("");
    expect(megabytes(0)).toBe("");
  });
});
