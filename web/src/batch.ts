import { Cancelled, GatewayError, ROOM_WAIT, byteBudget, sleep, type OnClash } from "./gateway";

/**
 * How a batch of uploads is paced (#327): more files start while fewer than
 * files are in flight and they fit in bytes, each counting its current piece
 * (its size, at most one Upload Part). Photos run about 8 at once, videos
 * about 3, well under the Gateway's 128 MiB of Parts in flight.
 */
export const UPLOAD_PACE = { files: 8, bytes: 48 << 20 };

/** The Owner's answer to a clash: a choice, or null to stop, and whether it answers every later clash too. */
export interface ClashAnswer {
  choice: OnClash | null;
  all: boolean;
}

/** A clash prompt waiting for the Owner's answer; remaining counts the other items in the batch that may clash too. */
export interface ClashQuestion {
  name: string;
  choices: OnClash[];
  remaining: number;
  answer: (choice: OnClash | null, all: boolean) => void;
}

/** How many items of a batch run at once: at most files, while their weights fit in bytes. */
export interface Pace<T> {
  files: number;
  bytes: number;
  weight: (item: T) => number;
}

/** What a batch asks of whoever runs it: answers to clashes, and word of room and failures. */
export interface BatchHost {
  ask: (name: string, choices: OnClash[], remaining: number) => Promise<ClashAnswer>;
  full: (full: boolean) => void;
  failed: (name: string, err: unknown) => void;
}

/** Runs one change per item, as runBatch does, on the Drive's behalf; working says what is under way while it runs ("Moving 3 items…", #577). */
export type Each = <T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>, options?: { working?: string }) => Promise<void>;

/**
 * Runs attempt until it succeeds. When the Gateway has no room (507), it says
 * so through full, waits and tries again, however long it takes (#317); an
 * abort while waiting ends it with Cancelled.
 */
export async function retryWhileFull(attempt: () => Promise<unknown>, full: (full: boolean) => void, signal?: AbortSignal): Promise<void> {
  for (;;) {
    try {
      await attempt();
      return full(false);
    } catch (err) {
      if (!(err instanceof GatewayError && err.full)) throw err;
      full(true);
      await sleep(ROOM_WAIT, signal);
      if (signal?.aborted) throw new Cancelled();
    }
  }
}

/**
 * Runs one change per item, asking on a clash one question at a time;
 * paced, several run at once while they fit (#323, #327). A choice for "all"
 * answers every later clash in the batch, and a question not yet on screen
 * too. Each item waits out a full Gateway (#317). Stopping at a clash, a
 * Locked Gateway or an abort (#325) lets those already started finish and
 * starts no more.
 */
export async function runBatch<T extends { name: string }>(
  items: T[],
  choices: OnClash[],
  run: (item: T, onClash: OnClash) => Promise<unknown>,
  host: BatchHost,
  pace?: Pace<T>,
  signal?: AbortSignal,
): Promise<void> {
  let always: OnClash | null = null;
  let stopped = false;
  let next = 0;
  let questions: Promise<unknown> = Promise.resolve();
  const budget = byteBudget(pace?.bytes ?? 0);
  const askAbout = (name: string) => {
    const answer = questions.then(() => (always ? { choice: always, all: true } : host.ask(name, choices, items.length - next)));
    questions = answer;
    return answer;
  };
  const attempt = (item: T, onClash: OnClash) => retryWhileFull(() => run(item, onClash), host.full, signal);
  const one = async (item: T) => {
    try {
      await attempt(item, always ?? "");
    } catch (err) {
      if (!(err instanceof GatewayError && err.clash)) throw err;
      const { choice, all } = await askAbout(item.name);
      if (!choice) return (stopped = true);
      if (all) always = choice;
      await attempt(item, choice);
    }
  };
  const worker = async () => {
    while (!stopped && !signal?.aborted && next < items.length) {
      const item = items[next++];
      const weight = pace?.weight(item) ?? 0;
      await budget.take(weight);
      try {
        if (signal?.aborted) break;
        await one(item);
      } catch (err) {
        if (err instanceof Cancelled) break;
        host.failed(item.name, err);
        if (err instanceof GatewayError && err.locked) stopped = true;
      } finally {
        budget.give(weight);
      }
    }
  };
  await Promise.all(Array.from({ length: Math.max(1, Math.min(pace?.files ?? 1, items.length)) }, worker));
}
