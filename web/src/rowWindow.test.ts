import { describe, expect, it } from "vitest";
import { rowWindow } from "./rowWindow";

describe("rowWindow", () => {
  it("draws the rows near the screen and holds the space of the rest", () => {
    // 10,000 rows of 65px below a 300px header, scrolled to row 1,000, on an 845px screen.
    const w = rowWindow(10_000, 65, 300, 300 + 1000 * 65, 845);
    expect(w).toEqual({ start: 980, end: 1033, above: 980 * 65, below: (10_000 - 1033) * 65 });
  });

  it("stays inside the list at both ends", () => {
    expect(rowWindow(500, 65, 300, 0, 845)).toMatchObject({ start: 0, above: 0 });
    expect(rowWindow(500, 65, 300, 1e7, 845)).toMatchObject({ start: 500, end: 500, below: 0 });
  });
});
