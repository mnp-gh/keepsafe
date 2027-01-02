import type { Session } from "./gateway";
import { useStatus, useTestSpeed } from "./queries";
import { explain, Icon, useNotice } from "./ui";

interface Rate {
  down: number;
  up: number;
}

/** A speed in MB/s, or "" for one too slow to show a figure. */
export function megabytes(perSecond: number): string {
  const mb = perSecond / 2 ** 20;
  if (mb < 0.05) return "";
  return `${mb.toLocaleString(undefined, { maximumFractionDigits: mb < 10 ? 1 : 0 })} MB/s`;
}

const ways = ({ down, up }: Rate) => [
  { arrow: "↓", word: "down", speed: megabytes(down) },
  { arrow: "↑", word: "up", speed: megabytes(up) },
].filter((each) => each.speed);

/** How fast an account transfers, down and up, only the ways in use (#615). */
export function Speed({ rate, before = "" }: { rate?: Rate; before?: string }) {
  const used = rate ? ways(rate) : [];
  if (used.length === 0) return null;
  return (
    <>
      {before}
      <span className="figure" role="img" aria-label={used.map((each) => `${each.word} ${each.speed}`).join(", ")}>
        {used.map((each) => `${each.arrow}\u00a0${each.speed.replace(" ", "\u00a0")}`).join(" ")}
      </span>
    </>
  );
}

/** An account's speed now, and a test of it, in its sheet; a result shows until the sheet closes (#615). */
export function SpeedItem({ session, account }: { session: Session; account: string }) {
  const start = useTestSpeed(session, account);
  const waiting = (test?: { running: boolean }) => start.isPending || (start.isSuccess && !!test?.running);
  const gateway = useStatus({ refetchInterval: start.isSuccess ? 2_000 : 10_000 });
  const live = gateway.data?.accounts?.find((each) => each.id === account);
  const notice = useNotice();
  const busy = waiting(live?.speed_test);
  const run = () => busy || start.mutate(undefined, { onError: (err) => notice({ text: explain(err) }) });
  return (
    <button className="sheet-item" aria-busy={busy} onClick={run}>
      <Icon name="flip" />
      <span className="sheet-text">
        {busy ? "Testing speed…" : "Test speed"}
        <span className="sheet-reason">
          <span role="status">
            <Result test={start.isSuccess && !busy ? live?.speed_test : undefined} />
          </span>
          <Speed rate={live?.speed} before=" Now: " />
        </span>
      </span>
    </button>
  );
}

function Result({ test }: { test?: Rate & { error?: string } }) {
  if (!test) return <>Sends a 16 MB file and reads it back.</>;
  if (test.error) return <>Failed: {test.error}.</>;
  return <Speed rate={test} before="Test: " />;
}
