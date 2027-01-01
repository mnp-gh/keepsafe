import type { UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import type { Building, Entry } from "./gateway";
import { useBuilding } from "./useBuilding";
import { useRowWindow } from "./rowWindow";
import { Icon, explain, formatSize } from "./ui";

export function Listing({
  title,
  query,
  size,
  partial,
  empty,
  row,
}: {
  title: string;
  query: UseQueryResult<Entry[]>;
  size?: number;
  partial?: boolean;
  empty: string;
  row: (entry: Entry) => ReactNode;
}) {
  const building = useBuilding(query.isPending, query.refetch);
  const shown = useRowWindow(query.data?.length ?? 0);
  return (
    <>
      <h1 className="section">
        {title}
        {query.data && (
          <span className="number">
            {partial ? "Loading…" : query.data.length === 1 ? "1 item" : `${query.data.length.toLocaleString()} items`}
            {!!size && ` · ${formatSize(size)}`}
          </span>
        )}
      </h1>
      {building && <BuildingIndex building={building} />}
      {query.isPending && !building && (
        <ul className="rows" aria-busy="true" aria-label="Loading">
          {[0, 1, 2, 3].map((i) => (
            <li key={i} className="row skeleton" />
          ))}
        </ul>
      )}
      {query.isError && (
        <p className="error" role="alert">
          {explain(query.error)}{" "}
          <button className="link" onClick={() => query.refetch()}>
            Try again
          </button>
        </p>
      )}
      {query.data?.length === 0 && <p className="quiet empty">{empty}</p>}
      {!!query.data?.length && (
        <ul className="rows" ref={shown.list} style={{ paddingTop: shown.above, paddingBottom: shown.below }} aria-busy={partial}>
          {query.data.slice(shown.start, shown.end).map(row)}
        </ul>
      )}
    </>
  );
}

const BUILDING_STEPS: [Building["step"], string][] = [
  ["snapshot", "Reading the Snapshot"],
  ["journal", "Replaying the Journal"],
];

const MOVING_STEP: [Building["step"], string] = ["moving", "Moving the Journal"];

function BuildingIndex({ building }: { building: Building }) {
  const moving = building.step === "moving";
  const steps = moving ? [MOVING_STEP, ...BUILDING_STEPS] : BUILDING_STEPS;
  const at = steps.findIndex(([step]) => step === building.step);
  const counted = (building.step === "journal" || moving) && building.total > 0;
  return (
    <section className="building" role="status" aria-label="Building the index">
      <p className="building-title">Building the index</p>
      <p className="quiet">After each Unlock the Gateway rebuilds it from the Storage Backend. Your files appear here when it's done.</p>
      {counted ? <progress max={building.total} value={building.done} aria-label={moving ? "Journal objects copied" : "Journal records replayed"} /> : <div className="sweep" aria-hidden="true" />}
      <ol className="building-steps">
        {steps.map(([step, label], i) => (
          <li key={step} className={i < at ? "done" : i === at ? "current" : undefined} aria-current={i === at ? "step" : undefined}>
            <span className="step-mark">{i < at && <Icon name="check" size={16} />}</span>
            {label}
            {i === at && counted && (
              <span className="number">
                {building.done.toLocaleString()} of {building.total.toLocaleString()} {moving ? "copied" : "records"}
              </span>
            )}
          </li>
        ))}
      </ol>
    </section>
  );
}
