import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { play } from "./download";
import type { Entry, FileEntry, Session } from "./gateway";
import { inBackground } from "./protection";
import { keys } from "./queries";
import { makeThumbnail, mediaType, thumbnailURL, videoThumbnail } from "./thumbnails";
import { Skipped, thumbnailsOf, type Thumbnails } from "./thumbnailQueue";

const MAKE_FRAME_WAIT_MS = 20_000;
const MAKE_IMAGE_MAX = 64 << 20;

/** Whether this browser should make the row's missing thumbnail (#339): a photo or video the Owner can read, Stored without one. */
export function fillable(session: Session, entry: Entry, { unmakeable }: Thumbnails): entry is FileEntry {
  const type = mediaType(entry.name);
  return (
    session.role === "owner" &&
    !entry.folder &&
    !entry.protected &&
    !entry.trashed &&
    entry.state === "stored" &&
    !!entry.version &&
    !unmakeable.has(entry.version) &&
    !!type &&
    (type.startsWith("video") || (type.startsWith("image") && entry.size <= MAKE_IMAGE_MAX))
  );
}

async function makeMissing(session: Session, entry: FileEntry, { made, unmakeable }: Thumbnails): Promise<Uint8Array<ArrayBuffer>> {
  const version = entry.version;
  const type = mediaType(entry.name) ?? "";
  const source = inBackground(session, { entry: entry.id, version, size: entry.size });
  let jpeg: string | undefined;
  try {
    if (type.startsWith("video")) {
      const playing = await play(source, type);
      try {
        jpeg = await videoThumbnail(playing.url, MAKE_FRAME_WAIT_MS);
      } finally {
        playing.stop();
      }
    } else {
      jpeg = await makeThumbnail(new Blob([await source.slice(0, source.size).arrayBuffer()], { type }));
    }
  } catch {}
  if (!jpeg) {
    unmakeable.add(version);
    throw new Error("No thumbnail");
  }
  await session.addThumbnail(entry.id, version, jpeg);
  made.add(version);
  return Uint8Array.from(atob(jpeg), (c) => c.charCodeAt(0));
}

/**
 * A row's thumbnail URL, fetched once spot is within about a screen of view
 * (#216), or made by this browser when it is missing (#339).
 */
export function useThumbnail(session: Session, entry: FileEntry) {
  const client = useQueryClient();
  const mine = thumbnailsOf(client);
  const spot = useRef<HTMLSpanElement>(null);
  const near = useRef(false);
  const [wanted, setWanted] = useState(false);
  useEffect(() => {
    const watcher = new IntersectionObserver(([seen]) => ((near.current = seen.isIntersecting), seen.isIntersecting && setWanted(true)), { rootMargin: "100% 0px" });
    if (spot.current) watcher.observe(spot.current);
    return () => watcher.disconnect();
  }, []);
  const key = keys.thumbnail(entry.id, entry.version);
  const thumbnail = useQuery({
    queryKey: key,
    queryFn: async () => {
      try {
        const missing = !entry.thumbnail && !mine.made.has(entry.version);
        const jpeg = missing ? await mine.making(() => makeMissing(session, entry, mine), () => near.current) : await mine.fetching(() => session.thumbnail(entry.id, entry.version), () => near.current);
        return thumbnailURL(jpeg);
      } catch (err) {
        if (err instanceof Skipped) setWanted(false);
        throw err;
      }
    },
    enabled: wanted,
    staleTime: Infinity,
    retry: false,
  });
  const keep = useEffectEvent((url: string) => mine.kept.keep(key, url));
  useEffect(() => {
    if (thumbnail.data) keep(thumbnail.data);
  }, [thumbnail.data]);
  return { spot, url: thumbnail.data };
}
