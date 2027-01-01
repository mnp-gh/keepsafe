import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { Skipped, THUMBNAILS_AT_ONCE, THUMBNAILS_KEPT, keeper, queue, thumbnailsOf } from "./thumbnailQueue";

describe("thumbnail loading", () => {
  it("runs at most n at once and skips one no longer wanted by its turn", async () => {
    const run = queue(2);
    let now = 0;
    let most = 0;
    const releases: (() => void)[] = [];
    const task = () =>
      new Promise<void>((resolve) => {
        most = Math.max(most, ++now);
        releases.push(() => (now--, resolve()));
      });
    const done = [run(task), run(task), run(task, () => false), run(task)];
    await Promise.resolve();
    expect(most).toBe(2);
    releases.shift()!();
    await expect(done[2]).rejects.toBeInstanceOf(Skipped);
    while (releases.length) releases.shift()!(), await new Promise((r) => setTimeout(r));
    await Promise.all([done[0], done[1], done[3]]);
    expect(most).toBe(2);
  });

  it("keeps the last max, freeing the oldest", () => {
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    const forgotten: unknown[] = [];
    const kept = keeper(2, (key) => forgotten.push(key[1]));
    kept.keep(["thumbnail", "a"], "blob:a");
    kept.keep(["thumbnail", "b"], "blob:b");
    kept.keep(["thumbnail", "a"], "blob:a"); // used again: now newest
    kept.keep(["thumbnail", "c"], "blob:c");
    expect(forgotten).toEqual(["b"]);
    expect(revoke).toHaveBeenCalledWith("blob:b");
    revoke.mockRestore();
  });

  it("keeps each session's thumbnails apart, by its query client", () => {
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    const before = new QueryClient();
    const after = new QueryClient();
    expect(thumbnailsOf(before)).toBe(thumbnailsOf(before));
    thumbnailsOf(before).made.add("v1");
    thumbnailsOf(before).unmakeable.add("v2");
    expect(thumbnailsOf(after).made.size).toBe(0);
    expect(thumbnailsOf(after).unmakeable.size).toBe(0);

    before.setQueryData(["thumbnail", "e0"], "blob:0");
    after.setQueryData(["thumbnail", "e0"], "blob:0");
    for (let i = 0; i <= THUMBNAILS_KEPT; i++) thumbnailsOf(before).kept.keep(["thumbnail", `e${i}`], `blob:${i}`);
    expect(before.getQueryData(["thumbnail", "e0"])).toBeUndefined();
    expect(after.getQueryData(["thumbnail", "e0"])).toBe("blob:0");
    revoke.mockRestore();
  });

  it("gives each session its own fetch and make queues", async () => {
    const before = thumbnailsOf(new QueryClient());
    const after = thumbnailsOf(new QueryClient());
    for (const name of ["fetching", "making"] as const) {
      const releases: (() => void)[] = [];
      const held = Array.from({ length: THUMBNAILS_AT_ONCE }, () => before[name](() => new Promise<void>((resolve) => releases.push(resolve))));
      let ran = false;
      await after[name](async () => (ran = true));
      expect(ran).toBe(true);
      while (releases.length) releases.shift()!(), await new Promise((r) => setTimeout(r));
      await Promise.all(held);
    }
  });
});
