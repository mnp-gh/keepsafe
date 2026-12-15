// The full-screen player: video or audio played through the worker, which
// asks this page for each range it needs, or an image read whole into memory.
// Back closes it. What it can't play, it offers to download.
import { useEffect, useRef, useState } from "react";
import type { Source } from "./crypto/keepsafe";
import { play } from "./download";
import { explain } from "./ui";

export function Player(props: { name: string; type: string; source: Source; onClose: () => void; onDownload: () => void }) {
  const { name, type, source, onClose } = props;
  const [url, setURL] = useState<string>();
  const [error, setError] = useState("");

  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    let stop = () => {};
    const opened = type.startsWith("image")
      ? source.slice(0, source.size).arrayBuffer().then((bytes) => {
          const url = URL.createObjectURL(new Blob([bytes], { type }));
          return { url, stop: () => URL.revokeObjectURL(url) };
        })
      : play(source, type);
    opened.then((playing) => ((stop = playing.stop), setURL(playing.url)), (err) => setError(explain(err)));
    return () => stop();
  }, [source, type]);

  // An entry of its own in history, so Back closes the player and not the folder. Pushed once:
  // a push on a later render would cancel a Back already on its way.
  useEffect(() => {
    history.pushState(null, "", location.href);
    const back = () => close.current();
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);

  const image = type.startsWith("image");
  const Media = type.startsWith("video") ? "video" : "audio";
  return (
    <div className="player" role="dialog" aria-modal="true" aria-label={name}>
      <div className="player-bar">
        <span className="player-name">{name}</span>
        <button className="band-action" onClick={() => history.back()}>
          Close
        </button>
      </div>
      <div className="player-stage">
        {url && !error && image && <img className="player-media" src={url} alt={name} onError={() => setError("This browser can't show this file.")} />}
        {url && !error && !image && <Media className="player-media" src={url} controls {...{ controlsList: "nodownload" }} autoPlay playsInline onError={() => setError("This browser can't play this file.")} />}
        {!url && !error && <p className="quiet">Opening…</p>}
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
    </div>
  );
}
