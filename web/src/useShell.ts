import { useMemo, useState } from "react";
import type { SheetsContext } from "./DriveSheets";
import type { Session } from "./gateway";
import { useAsking, useCompartments } from "./queries";
import { useAccountAdded } from "./useAccountAdded";
import { useBatch } from "./useBatch";
import { useChanges } from "./useChanges";
import { useDownloads } from "./useDownloads";
import { useFileOps } from "./useFileOps";
import { useListing } from "./useListing";
import { useNearPhotos } from "./useNearPhotos";
import { usePasswords } from "./usePasswords";
import { useSheets } from "./useSheets";
import { useTrail } from "./useTrail";
import { useUploads } from "./useUploads";
import { useWakeLock } from "./wakeLock";

/**
 * Everything the Drive's Shell shows: the open tab and folder, the Files API
 * of the open space (here), the selection (null outside Select mode), and
 * the batches, uploads, downloads and sheets under way. In a secure
 * Compartment, File Passwords seal in suite 2 too (#250).
 */
export function useShell(session: Session) {
  const owner = session.role === "owner";
  const [selected, setSelected] = useState<Set<string> | null>(null);
  const sheets = useSheets();
  useAccountAdded();
  const spaces = useCompartments(session);
  const trail = useTrail(owner, spaces.data, () => setSelected(null));
  const { tab, folder, space, browsing } = trail;
  const spaceKey = space?.space ?? "drive";
  const here = useMemo(() => session.in(space?.space), [session, space?.space]);
  const atList = browsing === "shared" && !space;
  const secureHere = !!spaces.data?.find((each) => each.id === space?.space)?.secure;
  const uploadsAsk = useAsking(here, spaceKey);
  const batch = useBatch();
  const passwords = usePasswords(here);
  const uploads = useUploads(session, here, folder.id, secureHere, batch);
  const downloads = useDownloads(here, passwords.readable);
  const browsingFiles = (tab === "drive" || tab === "shared") && !atList;
  const listed = useListing(here, spaceKey, folder.id, browsingFiles);
  const files = useFileOps({ session, here, secureHere, listed: listed.listing.data, passwords, each: batch.each, setUpload: uploads.setUpload, downloadAll: downloads.downloadAll });
  const nearPhoto = useNearPhotos(here, files.playing);
  const changes = useChanges(session, here, space?.space, secureHere, spaces.data, batch.each);
  useWakeLock(uploads.preparing || !!uploads.pending || !!uploads.upload || !!downloads.downloading);
  const selecting = selected !== null && browsingFiles;
  const chosen = (listed.listing.data ?? []).filter((entry) => selected?.has(entry.id));
  const at: SheetsContext = { session, here, space, spaceKey, folder, uploadsRequired: uploadsAsk.data !== "optional", each: batch.each, copyTo: changes.copyTo, onSelect: setSelected, uploads, passwords, clash: batch.clash };
  return { owner, selected, setSelected, selecting, chosen, sheets, trail, here, atList, browsingFiles, batch, passwords, uploads, downloads, listed, files, nearPhoto, changes, at };
}
