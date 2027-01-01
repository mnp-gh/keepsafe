import { useEffect, useEffectEvent, useRef } from "react";
import type { FileEntry, Session } from "./gateway";
import { imageURL } from "./Player";
import { inBackground, storedOf } from "./protection";
import { mediaType } from "./thumbnails";

/**
 * Photos read around the one open, by Entry and Version (#292), so a swipe
 * shows the next at once; the rest are let go. The returned nearPhoto reads
 * one in the background, never one with a File Password, which would ask;
 * one that fails says so only if it's opened. Reading one isn't opening
 * it; the one shown is reported as opened (#548).
 */
export function useNearPhotos(here: Session, playing: { media: FileEntry[]; at: number } | null) {
  const near = useRef(new Map<string, Promise<string>>());
  const reported = useRef("");

  function nearPhoto(entry: FileEntry | undefined): Promise<string> | undefined {
    const type = entry && mediaType(entry.name);
    if (!entry || entry.protected || !type?.startsWith("image")) return undefined;
    const key = `${entry.id}:${entry.version}`;
    let photo = near.current.get(key);
    if (!photo) {
      photo = imageURL(inBackground(here, storedOf(entry)), type);
      photo.catch(() => {});
      near.current.set(key, photo);
    }
    return photo;
  }

  const prune = useEffectEvent((shown: typeof playing) => {
    const current = shown?.media[shown.at];
    const key = current ? `${current.id}:${current.version}` : "";
    if (current && key !== reported.current && nearPhoto(current)) here.opened(current.id).catch(() => {});
    reported.current = key;
    const keep = new Set<string>();
    for (const by of [0, -1, 1]) {
      const entry = shown?.media[shown.at + by];
      if (entry && nearPhoto(entry)) keep.add(`${entry.id}:${entry.version}`);
    }
    for (const [key, photo] of near.current)
      if (!keep.has(key)) {
        near.current.delete(key);
        photo.then(URL.revokeObjectURL, () => {});
      }
  });
  useEffect(() => prune(playing), [playing]);

  return nearPhoto;
}
