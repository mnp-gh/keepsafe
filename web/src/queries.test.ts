import { describe, expect, it } from "vitest";
import { keys } from "./queries";

describe("keys", () => {
  it("keep the keys every screen caches and refreshes by", () => {
    expect([
      keys.status,
      keys.compartments,
      keys.passkey,
      keys.asking("drive"),
      keys.protection("c1"),
      keys.children("c1", "root"),
      keys.trash("drive"),
      keys.versions("e1"),
      keys.stored("drive", "e1", "v1"),
      keys.thumbnail("e1", "v1"),
    ]).toEqual([
      ["status"],
      ["compartments"],
      ["passkey"],
      ["settings", "drive"],
      ["protection", "c1"],
      ["children", "c1", "root"],
      ["trash", "drive"],
      ["versions", "e1"],
      ["stored", "drive", "e1", "v1"],
      ["thumbnail", "e1", "v1"],
    ]);
  });
});
