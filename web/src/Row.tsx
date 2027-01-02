import { useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { plaintextSize } from "./crypto/obsignet";
import { fileState, type Entry, type FileEntry, type Session } from "./gateway";
import { KeptSheet } from "./KeptSheet";
import { thumbnailsOf } from "./thumbnailQueue";
import { Icon, Seal, formatDate, formatSize, sealWords } from "./ui";
import { fillable, useThumbnail } from "./useThumbnail";

export function facts(entry: Entry): string {
  const meta = entry.folder
    ? ["Folder", entry.size > 0 && formatSize(entry.size), entry.mirror && "Mirrored", entry.archive ? "Archive" : entry.one_copy && "One copy"]
    : [
        entry.protected && "File Password",
        formatSize(entry.protected ? plaintextSize(entry.size) : entry.size),
        formatDate(entry.trashed ?? entry.modified),
        entry.name.includes("(Conflict Copy") && "Conflict Copy",
        entry.archive && "Archived",
        entry.cold && "Cold",
      ];
  return meta.filter(Boolean).join(" · ");
}

export function Row({ entry, session, selected, onOpen, actions }: { entry: Entry; session: Session; selected?: boolean; onOpen: () => void; actions?: ReactNode }) {
  const client = useQueryClient();
  const [asking, setAsking] = useState(false);
  const tappable = !entry.folder && session.role === "owner" && selected === undefined && !entry.trashed;
  return (
    <li className="row" aria-selected={selected}>
      <button className="row-main" onClick={onOpen} aria-pressed={selected}>
        {selected !== undefined && <span className="tick">{selected && <Icon name="check" size={18} />}</span>}
        {entry.thumbnail || fillable(session, entry, thumbnailsOf(client)) ? <Thumbnail session={session} entry={entry} /> : <Icon name={entry.folder ? "folder" : "file"} />}
        <span className="row-text">
          <span className="row-name">{entry.name}</span>
          <span className="row-meta">
            {entry.protected && <Icon name="lock" size={13} />}
            {facts(entry)}
          </span>
        </span>
        {entry.mirror && (
          <span className="mirror" title="Mirrored">
            <Icon name="mirror" size={16} />
          </span>
        )}
        {!entry.folder && !tappable && <Seal state={fileState(entry)} />}
      </button>
      {tappable && (
        <button className="row-seal" aria-label={`${sealWords[fileState(entry)]}: how ${entry.name} is kept`} onClick={() => setAsking(true)}>
          <Seal state={fileState(entry)} />
        </button>
      )}
      {asking && tappable && <KeptSheet session={session} entry={entry} onClose={() => setAsking(false)} />}
      {actions}
    </li>
  );
}

function Thumbnail({ session, entry }: { session: Session; entry: FileEntry }) {
  const { spot, url } = useThumbnail(session, entry);
  return (
    <span ref={spot} className="thumb-spot">
      {url ? <img className="thumb" src={url} alt="" width={40} height={40} /> : <Icon name="file" />}
    </span>
  );
}
