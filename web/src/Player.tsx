// The full-screen player: video or audio played through the worker, which
// asks this page for each range it needs, or an image read whole into memory.
// Swipes, the arrow keys and the edge chevrons step through the folder's
// media. Back closes it. What it can't play, it offers to download.
import { useEffect, useRef, useState } from "react";
import type { Source } from "./crypto/obsignet";
import { play } from "./download";
import { drawable, isHeic } from "./heic";
import { Icon, explain } from "./ui";

const SLIDE_MS = 220;
const animated = () => !matchMedia("(prefers-reduced-motion: reduce)").matches;
const CONTROLS = 64; // the height of a video's control strip, left to the player

export function Player(props: {
  name: string;
  type: string;
  source: Source;
  thumbnail?: string; // shown blurred, and as a video's poster, until the media is ready
  image?: Promise<string>; // the photo, already being read by the caller (#292)
  at: number; // its place among the folder's media, from 0
  count: number;
  /** Opens the media by away; false if a File Password was cancelled or it failed. */
  onStep: (by: 1 | -1) => Promise<boolean>;
  onClose: () => void;
  onDownload: () => void;
}) {
  const { name, type, source, thumbnail, image: ready, at, count, onClose } = props;
  const [url, setURL] = useState<string>();
  const [error, setError] = useState("");
  const [drag, setDrag] = useState(0); // px the finger has pulled the media
  const [parked, setParked] = useState(0); // where the media sits, in % of the stage: -100 or 100 while stepping
  const [gliding, setGliding] = useState(false); // drag and parked changes animate
  const [zoomed, setZoomed] = useState(false); // pinch-zoomed: horizontal pans move the page, not the media
  const stepping = useRef(false);
  const touch = useRef<{ id: number; x: number; y: number; t: number; swiping: boolean | null } | null>(null);
  const pulled = useRef(false); // the last pointer moved, so its click isn't a tap
  const stage = useRef<HTMLDivElement>(null);
  const hasPrev = at > 0;
  const hasNext = at < count - 1;

  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    let stop = () => {};
    let gone = false;
    setURL(undefined);
    setError("");
    const opened = ready
      ? ready.then((url) => ({ url, stop: () => {} })) // the caller lets it go
      : type.startsWith("image")
        ? imageURL(source, type).then((url) => ({ url, stop: () => URL.revokeObjectURL(url) }))
        : play(source, type);
    opened.then(
      (playing) => (gone ? playing.stop() : ((stop = playing.stop), setURL(playing.url))),
      (err) => gone || setError(explain(err)),
    );
    return () => ((gone = true), stop());
  }, [source, type, ready]);

  // An entry of its own in history, so Back closes the player and not the folder. Pushed once:
  // a push on a later render would cancel a Back already on its way.
  useEffect(() => {
    history.pushState(null, "", location.href);
    const back = () => close.current();
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);

  useEffect(() => {
    const viewport = visualViewport;
    if (!viewport) return;
    const resized = () => setZoomed(viewport.scale > 1.01);
    viewport.addEventListener("resize", resized);
    return () => viewport.removeEventListener("resize", resized);
  }, []);

  const springBack = () => (setGliding(animated()), setDrag(0));

  /** Slides the media out, opens the next one and slides it in; or springs back if there is none. */
  async function step(by: 1 | -1) {
    if (stepping.current) return;
    const animate = animated();
    if (!(by < 0 ? hasPrev : hasNext)) return springBack();
    stepping.current = true;
    const out = by < 0 ? 100 : -100;
    setGliding(animate);
    setDrag(0);
    setParked(out);
    const [moved] = await Promise.all([props.onStep(by), new Promise((done) => setTimeout(done, animate ? SLIDE_MS : 0))]);
    if (moved) {
      setGliding(false);
      setParked(-out); // the new media waits off the other side
      await new Promise((frame) => requestAnimationFrame(() => requestAnimationFrame(frame)));
    }
    setGliding(animate);
    setParked(0);
    stepping.current = false;
  }

  const stepRef = useRef(step);
  stepRef.current = step;
  useEffect(() => {
    const key = (event: KeyboardEvent) => {
      if (event.target instanceof HTMLInputElement || document.querySelector("dialog[open]")) return;
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      void stepRef.current(event.key === "ArrowLeft" ? -1 : 1);
    };
    addEventListener("keydown", key);
    return () => removeEventListener("keydown", key);
  }, []);

  function down(event: React.PointerEvent) {
    if (zoomed || stepping.current || !event.isPrimary) return;
    const media = (event.target as Element).closest("video, audio");
    if (media && event.clientY > media.getBoundingClientRect().bottom - CONTROLS) return;
    touch.current = { id: event.pointerId, x: event.clientX, y: event.clientY, t: event.timeStamp, swiping: null };
    pulled.current = false;
  }

  function move(event: React.PointerEvent) {
    const start = touch.current;
    if (!start || start.id !== event.pointerId) return;
    const dx = event.clientX - start.x;
    const dy = event.clientY - start.y;
    if (start.swiping === null && Math.max(Math.abs(dx), Math.abs(dy)) > 8) {
      start.swiping = Math.abs(dx) > Math.abs(dy);
      if (start.swiping) stage.current?.setPointerCapture(event.pointerId);
    }
    if (!start.swiping) return;
    pulled.current = true;
    const edge = (dx > 0 && !hasPrev) || (dx < 0 && !hasNext);
    setGliding(false);
    setDrag(edge ? dx / 3 : dx); // past an end it only gives a little
  }

  function up(event: React.PointerEvent) {
    const start = touch.current;
    touch.current = null;
    if (!start?.swiping || start.id !== event.pointerId) return;
    const dx = event.clientX - start.x;
    const fast = Math.abs(dx) / Math.max(1, event.timeStamp - start.t) > 0.5;
    const width = stage.current?.clientWidth ?? innerWidth;
    if (Math.abs(dx) > width / 4 || (fast && Math.abs(dx) > 32)) void step(dx < 0 ? 1 : -1);
    else springBack();
  }

  const image = type.startsWith("image");
  const Media = type.startsWith("video") ? "video" : "audio";
  return (
    <div className="player" role="dialog" aria-modal="true" aria-label={name}>
      <div className="player-bar">
        <span className="player-title">
          <span className="player-name">{name}</span>
          {count > 1 && (
            <span className="player-count">
              {at + 1} of {count}
            </span>
          )}
        </span>
        <button className="band-action" onClick={props.onDownload}>
          <Icon name="download" size={20} />
          Download
        </button>
        <button className="band-action" onClick={() => history.back()}>
          Close
        </button>
      </div>
      <div
        ref={stage}
        className="player-stage"
        style={{ touchAction: zoomed ? "auto" : "pan-y pinch-zoom" }}
        onPointerDown={down}
        onPointerMove={move}
        onPointerUp={up}
        onPointerCancel={up}
        onClickCapture={(event) => pulled.current && (event.preventDefault(), event.stopPropagation(), (pulled.current = false))}
      >
        <div
          className="player-slide"
          style={{ transform: `translateX(calc(${parked}% + ${drag}px))`, transition: gliding ? `transform ${SLIDE_MS}ms cubic-bezier(0.16, 1, 0.3, 1)` : "none" }}
        >
          {url && !error && image && <img className="player-media" src={url} alt={name} draggable={false} onError={() => setError("This browser can't show this file.")} />}
          {url && !error && !image && <Media className="player-media" src={url} controls {...{ controlsList: "nodownload", poster: Media === "video" ? thumbnail : undefined }} autoPlay playsInline onError={() => setError("This browser can't play this file.")} />}
          {!url && !error && (thumbnail ? <img className="player-media player-placeholder" src={thumbnail} alt="" draggable={false} /> : <p className="quiet">Opening…</p>)}
          {error && (
            <div className="player-failed">
              <p className="error" role="alert">
                {error}
              </p>
              <button className="button" onClick={props.onDownload}>
                Download
              </button>
            </div>
          )}
        </div>
        {!url && !error && <span className="sweep" role="status" aria-label="Opening" />}
        {hasPrev && (
          <button className="player-step previous" aria-label="Previous" onClick={() => step(-1)}>
            <Icon name="back" />
          </button>
        )}
        {hasNext && (
          <button className="player-step next" aria-label="Next" onClick={() => step(1)}>
            <Icon name="chevron" />
          </button>
        )}
      </div>
    </div>
  );
}

/** An object URL showing a photo read whole from source, HEIC decoded where the browser can't. */
export async function imageURL(source: Source, type: string): Promise<string> {
  const image = new Blob([await source.slice(0, source.size).arrayBuffer()], { type });
  return URL.createObjectURL(isHeic(image) ? await drawable(image) : image);
}
