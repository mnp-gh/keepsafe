import { useEffect, useRef } from "react";
import type { Building } from "./gateway";
import { useStatus } from "./queries";

/**
 * While a listing waits on the Gateway rebuilding its Index after Unlock,
 * how far it has got, polled each second (the Owner's only: a Guest's
 * status has no index). It polls for as long as the listing waits: just
 * after Unlock the Index is "not loaded" until Storage connects, and only
 * then "rebuilding". Once it is done the listing asks again at once,
 * rather than at its next retry.
 */
export function useBuilding(waiting: boolean, refetch: () => unknown): Building | undefined {
  const gateway = useStatus({ enabled: waiting, refetchInterval: 1000 });
  const building = waiting && gateway.data?.index === "rebuilding" ? (gateway.data.building ?? { step: "snapshot", done: 0, total: 0 }) : undefined;
  const rebuilding = !!building;
  const was = useRef(false);
  useEffect(() => {
    if (was.current && !rebuilding && waiting) refetch();
    was.current = rebuilding;
  }, [rebuilding, waiting, refetch]);
  return building;
}
