import { afterEach, describe, expect, it, vi } from "vitest";
import { runBatch, type BatchHost, type ClashAnswer } from "./batch";
import { GatewayError, ROOM_WAIT, type OnClash } from "./gateway";

const clash = () => new GatewayError(409, "something here already has that name");
const full = () => new GatewayError(507, "staging is full");

function host(answers: ClashAnswer[] = []) {
  const asked: string[] = [];
  const failed: string[] = [];
  const fulls: boolean[] = [];
  const h: BatchHost = {
    ask: async (name) => (asked.push(name), answers.shift() ?? { choice: null, all: false }),
    full: (on) => void fulls.push(on),
    failed: (name, err) => void failed.push(`${name}: ${err instanceof Error ? err.message : String(err)}`),
  };
  return { h, asked, failed, fulls };
}

const items = (...names: string[]) => names.map((name) => ({ name }));

afterEach(() => vi.useRealTimers());

describe("runBatch clashes", () => {
  it("asks once per clash and runs the item again with the choice", async () => {
    const { h, asked } = host([{ choice: "keep_both", all: false }]);
    const runs: [string, OnClash][] = [];
    await runBatch(items("a", "b"), ["keep_both", "skip"], async (item, onClash) => {
      runs.push([item.name, onClash]);
      if (item.name === "a" && onClash === "") throw clash();
    }, h);
    expect(asked).toEqual(["a"]);
    expect(runs).toEqual([["a", ""], ["a", "keep_both"], ["b", ""]]);
  });

  it("answers every later clash with a choice for all", async () => {
    const { h, asked } = host([{ choice: "skip", all: true }]);
    const runs: [string, OnClash][] = [];
    await runBatch(items("a", "b", "c"), ["skip"], async (item, onClash) => {
      runs.push([item.name, onClash]);
      if (onClash === "") throw clash();
    }, h);
    expect(asked).toEqual(["a"]);
    expect(runs).toEqual([["a", ""], ["a", "skip"], ["b", "skip"], ["c", "skip"]]);
  });

  it("stops starting items when the Owner stops at a clash", async () => {
    const { h } = host([{ choice: null, all: false }]);
    const ran: string[] = [];
    await runBatch(items("a", "b"), ["skip"], async (item) => {
      ran.push(item.name);
      throw clash();
    }, h);
    expect(ran).toEqual(["a"]);
  });

  it("asks one question at a time, with how many remain", async () => {
    const remaining: number[] = [];
    let open = 0;
    let most = 0;
    const h: BatchHost = {
      ask: async (_name, _choices, left) => {
        remaining.push(left);
        most = Math.max(most, ++open);
        await new Promise((resolve) => setTimeout(resolve, 1));
        open--;
        return { choice: "skip", all: false };
      },
      full: () => {},
      failed: () => {},
    };
    await runBatch(items("a", "b", "c"), ["skip"], async (_item, onClash) => {
      if (onClash === "") throw clash();
    }, h, { files: 3, bytes: 0, weight: () => 0 });
    expect(most).toBe(1);
    expect(remaining).toEqual([0, 0, 0]);
  });
});

describe("runBatch pacing", () => {
  it("runs one at a time without a pace", async () => {
    let open = 0;
    let most = 0;
    await runBatch(items("a", "b", "c"), [], async () => {
      most = Math.max(most, ++open);
      await Promise.resolve();
      open--;
    }, host().h);
    expect(most).toBe(1);
  });

  it("runs up to files at once while their weights fit", async () => {
    let open = 0;
    let most = 0;
    const work = async () => {
      most = Math.max(most, ++open);
      await new Promise((resolve) => setTimeout(resolve, 1));
      open--;
    };
    await runBatch(items("a", "b", "c", "d", "e"), [], work, host().h, { files: 3, bytes: 100, weight: () => 10 });
    expect(most).toBe(3);
    most = 0;
    await runBatch(items("a", "b", "c", "d", "e"), [], work, host().h, { files: 3, bytes: 100, weight: () => 50 });
    expect(most).toBe(2);
  });

  it("reports a failed item and carries on, but stops on a Locked Gateway", async () => {
    const { h, failed } = host();
    const ran: string[] = [];
    await runBatch(items("a", "b", "c"), [], async (item) => {
      ran.push(item.name);
      if (item.name === "a") throw new Error("broken");
      if (item.name === "b") throw new GatewayError(423, "locked");
    }, h);
    expect(failed).toEqual(["a: broken", "b: locked"]);
    expect(ran).toEqual(["a", "b"]);
  });
});

describe("runBatch when the Gateway is full", () => {
  it("waits and tries the same item again until there is room", async () => {
    vi.useFakeTimers();
    const { h, fulls, failed } = host();
    let tries = 0;
    const done = runBatch(items("a"), [], async () => {
      if (++tries < 3) throw full();
    }, h);
    await vi.advanceTimersByTimeAsync(ROOM_WAIT * 1000);
    expect(tries).toBe(2);
    await vi.advanceTimersByTimeAsync(ROOM_WAIT * 1000);
    await done;
    expect(tries).toBe(3);
    expect(fulls).toEqual([true, true, false]);
    expect(failed).toEqual([]);
  });
});

describe("runBatch abort", () => {
  it("starts no more items once aborted", async () => {
    const stop = new AbortController();
    const ran: string[] = [];
    await runBatch(items("a", "b", "c"), [], async (item) => {
      ran.push(item.name);
      if (item.name === "a") stop.abort();
    }, host().h, undefined, stop.signal);
    expect(ran).toEqual(["a"]);
  });

  it("ends a wait for room quietly", async () => {
    vi.useFakeTimers();
    const stop = new AbortController();
    const { h, failed } = host();
    let tries = 0;
    const done = runBatch(items("a", "b"), [], async () => {
      tries++;
      throw full();
    }, h, undefined, stop.signal);
    await vi.advanceTimersByTimeAsync(1000);
    stop.abort();
    await done;
    expect(tries).toBe(1);
    expect(failed).toEqual([]);
  });
});
