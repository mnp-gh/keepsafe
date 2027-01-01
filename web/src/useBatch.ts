import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { runBatch, type ClashAnswer, type ClashQuestion, type Pace } from "./batch";
import type { OnClash } from "./gateway";
import { explain, useNotice } from "./ui";

/** How a batch runs: what it shows while under way, its pace, and what stops it. */
export interface BatchOptions<T> {
  working?: string;
  pace?: Pace<T>;
  signal?: AbortSignal;
}

/**
 * Batches of changes on screen: the clash question waiting for an answer,
 * whether the Gateway is full, what the newest batch still running says it
 * is doing, and each, which runs a batch with runBatch, says what failed,
 * and refreshes every query when it is done.
 */
export function useBatch() {
  const [clash, setClash] = useState<ClashQuestion | null>(null);
  const [full, setFull] = useState(false);
  const [running, setRunning] = useState<{ text: string }[]>([]);
  const client = useQueryClient();
  const notice = useNotice();
  const ask = (name: string, choices: OnClash[], remaining: number) =>
    new Promise<ClashAnswer>((resolve) => setClash({ name, choices, remaining, answer: (choice, all) => (setClash(null), resolve({ choice, all })) }));
  async function each<T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>, options: BatchOptions<T> = {}) {
    const shown = options.working === undefined ? null : { text: options.working };
    if (shown) setRunning((all) => [...all, shown]);
    try {
      await runBatch(items, choices, run, { ask, full: setFull, failed: (name, err) => notice({ text: `${name}: ${explain(err)}` }) }, options.pace, options.signal);
    } finally {
      if (shown) setRunning((all) => all.filter((each) => each !== shown));
    }
    void client.invalidateQueries();
  }
  return { clash, full, setFull, working: running.at(-1)?.text ?? null, each };
}
