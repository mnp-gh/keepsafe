import { describe, expect, it } from "vitest";
import { partName, zipParts } from "./zipParts";

describe("zipParts", () => {
  const paths = (parts: { path: string }[][]) => parts.map((part) => part.map((item) => item.path));

  it("closes a part before a file that wouldn't fit, and gives a too-big file its own", () => {
    const items = [
      { path: "Photos/" },
      { path: "Photos/a.jpg", size: 400 },
      { path: "Photos/b.jpg", size: 400 },
      { path: "Photos/Trip/" },
      { path: "Photos/Trip/long.mov", size: 5000 },
      { path: "Photos/Trip/c.jpg", size: 100 },
      { path: "Empty/" },
    ];
    expect(paths(zipParts(items, 1000))).toEqual([
      ["Photos/", "Photos/a.jpg"],
      ["Photos/b.jpg", "Photos/Trip/"],
      ["Photos/Trip/long.mov"],
      ["Photos/Trip/c.jpg", "Empty/"],
    ]);
  });

  it("is one part when everything fits", () => {
    expect(zipParts([{ path: "a", size: 1 }, { path: "b/" }])).toHaveLength(1);
    expect(partName("Photos", 1, 1)).toBe("Photos.zip");
    expect(partName("Photos", 2, 15)).toBe("Photos (part 2 of 15).zip");
  });
});
