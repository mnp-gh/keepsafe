// Only the rows near the screen of a long list are put on the page (#216):
// a folder of thousands of photos scrolls as smoothly as one of fifty.
import { useEffect, useRef, useState } from "react";

/** Lists up to this many rows are drawn whole; page find sees every row. */
export const WINDOW_FROM = 300;
/** Rows drawn beyond each edge of the screen. */
const OVERSCAN = 20;

/** Which rows of count, each rowHeight tall, are near the screen, and the space above and below them. */
export function rowWindow(count: number, rowHeight: number, listTop: number, scrollTop: number, screen: number) {
  const first = Math.floor((scrollTop - listTop) / rowHeight);
  const start = Math.max(0, Math.min(count, first - OVERSCAN));
  const end = Math.max(start, Math.min(count, first + Math.ceil(screen / rowHeight) + OVERSCAN));
  return { start, end, above: start * rowHeight, below: (count - end) * rowHeight };
}

/** rowWindow for a list on the page, kept up to date as it scrolls; every row when count is small. */
export function useRowWindow(count: number) {
  const list = useRef<HTMLUListElement>(null);
  const [, redraw] = useState(0);
  const windowed = count > WINDOW_FROM;
  useEffect(() => {
    if (!windowed) return;
    let frame = 0;
    const update = () => (cancelAnimationFrame(frame), (frame = requestAnimationFrame(() => redraw((n) => n + 1))));
    window.addEventListener("scroll", update, { passive: true });
    window.addEventListener("resize", update);
    update();
    return () => (cancelAnimationFrame(frame), window.removeEventListener("scroll", update), window.removeEventListener("resize", update));
  }, [windowed]);
  if (!windowed || !list.current) return { list, start: 0, end: windowed ? Math.min(count, 2 * OVERSCAN) : count, above: 0, below: 0 };
  const row = list.current.querySelector<HTMLElement>(":scope > li");
  const listTop = list.current.getBoundingClientRect().top + window.scrollY;
  return { list, ...rowWindow(count, row?.offsetHeight || 65, listTop, window.scrollY, window.innerHeight) };
}
