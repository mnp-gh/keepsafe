import { useQueryClient } from "@tanstack/react-query";
import { download } from "./download";
import type { FileEntry } from "./gateway";
import { Player } from "./Player";
import { storedOf } from "./protection";
import { keys } from "./queries";
import { mediaType } from "./thumbnails";
import { explain, useNotice } from "./ui";
import type { Playing } from "./useFileOps";
import type { Passwords } from "./usePasswords";

/** The Player on the media open, stepping through the folder's media; the notice sits above it, so a download leaves it open (#294). */
export function Playback(props: {
  playing: Playing;
  image: Promise<string> | undefined;
  readable: Passwords["readable"];
  onPlay: (playing: Playing | null) => void;
}) {
  const { playing, image, readable, onPlay } = props;
  const client = useQueryClient();
  const notice = useNotice();
  const shown: FileEntry | undefined = playing.media[playing.at];
  return (
    <Player
      name={playing.name}
      type={playing.type}
      source={playing.source}
      thumbnail={shown && client.getQueryData<string>(keys.thumbnail(shown.id, shown.version))}
      image={image}
      at={playing.at}
      count={playing.media.length}
      onStep={async (by) => {
        const entry = playing.media[playing.at + by];
        try {
          const source = entry && (await readable(storedOf(entry), entry.protected, entry.name));
          if (!source) return false;
          onPlay({ ...playing, name: entry.name, type: mediaType(entry.name) ?? "", source, at: playing.at + by });
          return true;
        } catch (err) {
          notice({ text: `${entry.name}: ${explain(err)}` });
          return false;
        }
      }}
      onClose={() => onPlay(null)}
      onDownload={() => {
        notice({ text: `Downloading ${playing.name}…` });
        download(playing.source, playing.name).catch((err) => notice({ text: `${playing.name}: ${explain(err)}` }));
      }}
    />
  );
}
