import { describe, expect, it, vi } from "vitest";
import { Skipped, keeper, queue } from "./thumbnailQueue";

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
});
