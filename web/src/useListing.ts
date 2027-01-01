import { useQuery, useQueryClient } from "@tanstack/react-query";
import { children } from "./api";
import type { Listed, Session } from "./gateway";
import { keys } from "./queries";

/**
 * A folder's children, its size, and whether more pages are on their way.
 * Every "children" query holds a Listed, so the folder picker can share its
 * cache. A big folder shows its first page at once, the rest coming in
 * behind (#216), and a refetch keeps showing the whole folder it had until
 * the new one is complete.
 */
export function useListing(here: Session, spaceKey: string, folderID: string, enabled: boolean) {
  const client = useQueryClient();
  const childrenKey = keys.children(spaceKey, folderID);
  const listed = {
    queryKey: childrenKey,
    queryFn: () =>
      children(here, folderID, (sofar) => {
        const had = client.getQueryData<Listed>(childrenKey);
        if (!had || had.partial) client.setQueryData(childrenKey, sofar);
      }),
    enabled,
  };
  const listing = useQuery({ ...listed, select: (listed: Listed) => listed.entries });
  const partial = useQuery({ ...listed, select: (listed: Listed) => !!listed.partial }).data;
  const size = useQuery({ ...listed, select: (listed: Listed) => listed.size }).data;
  return { listing, partial, size };
}
