// How a folder's thumbnails load (#216): only for rows near the screen, a few
// at a time, and only the most recent few hundred are kept, so a folder of
// thousands of photos neither floods the Gateway nor fills a phone's memory.
import type { QueryClient } from "@tanstack/react-query";

/** Fetches at once; a row that has left by its turn is skipped. */
export const THUMBNAILS_AT_ONCE = 6;
/** Thumbnails kept, about 20 KB each; older ones are freed and fetched again if needed. */
export const THUMBNAILS_KEPT = 500;

/** Runs tasks at most n at a time, in order; one no longer wanted by its turn throws Skipped. */
export function queue(n: number) {
  let running = 0;
  const waiting: (() => void)[] = [];
  return async <T>(task: () => Promise<T>, wanted: () => boolean = () => true): Promise<T> => {
    while (running >= n) await new Promise<void>((resolve) => waiting.push(resolve));
    if (!wanted()) {
      waiting.shift()?.();
      throw new Skipped();
    }
    running++;
    try {
      return await task();
    } finally {
      running--;
      waiting.shift()?.();
    }
  };
}

export class Skipped extends Error {
  constructor() {
    super("Skipped: scrolled away");
  }
}

/** Keeps the last max object URLs by key, revoking the oldest and telling forget. */
export function keeper(max: number, forget: (key: readonly unknown[]) => void) {
  const kept = new Map<string, { key: readonly unknown[]; url: string }>();
  return {
    /** Keeps url, or marks it just used. */
    keep(key: readonly unknown[], url: string) {
      const id = JSON.stringify(key);
      kept.delete(id);
      kept.set(id, { key, url });
      for (const [oldest, { key, url }] of kept) {
        if (kept.size <= max) break;
        kept.delete(oldest);
        URL.revokeObjectURL(url);
        forget(key);
      }
    },
  };
}

/** One session's thumbnails: their fetch and make queues, those kept, and the Versions this browser gave one or couldn't. */
export type Thumbnails = { fetching: ReturnType<typeof queue>; making: ReturnType<typeof queue>; kept: ReturnType<typeof keeper>; made: Set<string>; unmakeable: Set<string> };

const MADE_AT_ONCE = 2;

const sessions = new WeakMap<QueryClient, Thumbnails>();

/**
 * The thumbnails of the session whose queries client holds. Each Unlock
 * makes a new client, so a Lock, a sign-out or another session starts empty.
 */
export function thumbnailsOf(client: QueryClient): Thumbnails {
  let thumbnails = sessions.get(client);
  if (!thumbnails) {
    thumbnails = {
      fetching: queue(THUMBNAILS_AT_ONCE),
      making: queue(MADE_AT_ONCE),
      kept: keeper(THUMBNAILS_KEPT, (old) => client.removeQueries({ queryKey: old, exact: true })),
      made: new Set(),
      unmakeable: new Set(),
    };
    sessions.set(client, thumbnails);
  }
  return thumbnails;
}
