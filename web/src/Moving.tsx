import type { Movement } from "./gateway";
import { formatSpeed, formatStorage } from "./ui";

const KINDS: Record<string, string> = {
  journal: "Its Journal, at the next Unlock",
  compartment: "At the next Unlock",
  onto: "Onto the accounts",
  drain: "Draining",
  accounts: "Accounts changed",
  archive: "Archiving",
  cold: "Cooling",
  convert: "Converting",
};

/** Moving now (#574): each movement, where from and to, what is left, and how fast each one being worked goes; hidden when nothing moves. */
export function MovingSection({ moving, names, places }: { moving: Movement[]; names: (id: string) => string; places: (space: string) => string }) {
  if (moving.length === 0) return null;
  return (
    <>
      <h2 className="section">Moving now</h2>
      <dl className="facts moving">
        {moving.map((each) => (
          <div key={`${each.space}/${each.kind}`} className="facts-row">
            <dt>{places(each.space)}</dt>
            <dd>
              {each.kind === "convert" ? "Stored files, to the new protection" : `${accountsLabel(each.from, names, "the accounts")} → ${accountsLabel(each.to, names, each.kind === "journal" && !each.space ? "the Journal Accounts" : "the accounts")}`}
              {progress(each, names).map((line) => (
                <span key={line} className="row-meta">
                  {line}
                </span>
              ))}
            </dd>
          </div>
        ))}
      </dl>
    </>
  );
}

function accountsLabel(ids: string[] | null | undefined, names: (id: string) => string, none: string): string {
  if (!ids?.length) return none;
  const named = ids.map(names);
  if (named.length > 3) return `${named.slice(0, 2).join(", ")} and ${named.length - 2} more`;
  return named.length === 1 ? named[0] : `${named.slice(0, -1).join(", ")} and ${named[named.length - 1]}`;
}

function progress(each: Movement, names: (id: string) => string): string[] {
  const kind = KINDS[each.kind] ?? each.kind;
  if (each.kind === "journal" && each.space) return ["Its Journal", journalState(each, "moving")];
  if (each.kind === "journal" && each.to?.length) return ["Drive's Journal", journalState(each, "copying")];
  if (each.kind === "journal" || each.kind === "compartment") return [kind];
  const left = `${kind} · ${each.files.toLocaleString()} ${each.files === 1 ? "file" : "files"}, ${formatStorage(each.bytes)}${each.of ? ` of ${formatStorage(each.of)}` : ""} left`;
  if (each.stuck && !each.working) return [left, `${each.kind === "convert" ? "paused" : "stuck"}: ${each.stuck}`];
  if (each.waiting?.length) return [left, `waiting: ${accountsLabel(each.waiting, names, "")} slowed down`];
  if (each.working && each.speed) return [left, `${formatSpeed(each.speed)} · ${eta(each.bytes / each.speed)}`];
  return [left, each.working ? "moving" : "next"];
}

function journalState({ stuck, done = 0, total = 0 }: Movement, verb: string): string {
  if (stuck) return `stuck: ${stuck}`;
  if (total === 0) return verb;
  return done < total ? `${verb} · ${done.toLocaleString()} of ${total.toLocaleString()}` : "checking";
}

function eta(seconds: number): string {
  if (seconds < 60) return "under a minute";
  if (seconds < 3600) return `about ${Math.round(seconds / 60)} min`;
  if (seconds < 48 * 3600) return `about ${Math.round(seconds / 3600)} h`;
  return `about ${Math.round(seconds / 86400)} days`;
}
