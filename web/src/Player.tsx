// The full-screen player: video or audio played through the worker, which
// asks this page for each range it needs. Back closes it.
import { useEffect, useState } from "react";
import type { Source } from "./crypto/keepsafe";
import { play } from "./download";
import { explain } from "./ui";

export function Player({ name, type, source, onClose }: { name: string; type: string; source: Source; onClose: () => void }) {
  const [url, setURL] = useState<string>();
  const [error, setError] = useState("");

  useEffect(() => {
    let stop = () => {};
    play(source, type).then((playing) => ((stop = playing.stop), setURL(playing.url)), (err) => setError(explain(err)));
    // An entry of its own in history, so Back closes the player and not the folder.
    history.pushState(null, "", location.href);
    addEventListener("popstate", onClose);
    return () => {
      stop();
      removeEventListener("popstate", onClose);
    };
  }, [source, type, onClose]);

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
        {url && <Media className="player-media" src={url} controls {...{ controlsList: "nodownload" }} autoPlay playsInline onError={() => setError("This browser can't play this file.")} />}
        {!url && !error && <p className="quiet">Opening…</p>}
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}
