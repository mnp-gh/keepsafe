import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { runBatch, type ClashAnswer, type ClashQuestion, type Pace } from "./batch";
import type { OnClash } from "./gateway";
import { explain, useNotice } from "./ui";

/**
 * Batches of changes on screen: the clash question waiting for an answer,
 * whether the Gateway is full, and each, which runs a batch with runBatch,
 * says what failed, and refreshes every query when it is done.
 */
export function useBatch() {
  const [clash, setClash] = useState<ClashQuestion | null>(null);
  const [full, setFull] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();
  const ask = (name: string, choices: OnClash[], remaining: number) =>
    new Promise<ClashAnswer>((resolve) => setClash({ name, choices, remaining, answer: (choice, all) => (setClash(null), resolve({ choice, all })) }));
  async function each<T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>, pace?: Pace<T>, signal?: AbortSignal) {
    await runBatch(items, choices, run, { ask, full: setFull, failed: (name, err) => notice({ text: `${name}: ${explain(err)}` }) }, pace, signal);
    void client.invalidateQueries();
  }
  return { clash, full, setFull, each };
}
