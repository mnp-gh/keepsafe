import type { UseQueryResult } from "@tanstack/react-query";
import type { Each } from "./batch";
import { EntryActions } from "./EntryActions";
import type { Entry, Session } from "./gateway";
import { Listing } from "./Listing";
import { storedOf } from "./protection";
import { Row } from "./Row";
import type { FileOps } from "./useFileOps";

const toggled = (set: Set<string>, id: string) => new Set(set.has(id) ? [...set].filter((each) => each !== id) : [...set, id]);

/** The open folder's rows: a tap opens one, or in Select mode selects it; each has its ⋯ actions outside Select mode. */
export function FolderView(props: {
  here: Session;
  name: string;
  inCompartment: boolean;
  listed: { listing: UseQueryResult<Entry[]>; size: number | undefined; partial: boolean | undefined };
  selected: Set<string> | null;
  selecting: boolean;
  onSelect: (update: (selected: Set<string> | null) => Set<string>) => void;
  onOpenFolder: (entry: Entry) => void;
  each: Each;
  ops: FileOps;
  onMove: (entries: Entry[]) => void;
  onCopy: (entries: Entry[]) => void;
  onDelete: (entries: Entry[]) => void;
}) {
  const { here, name, inCompartment, listed, selected, selecting, onSelect, onOpenFolder, each, ops, onMove, onCopy, onDelete } = props;
  return (
    <Listing
      title={name}
      query={listed.listing}
      size={listed.size}
      partial={listed.partial}
      empty={inCompartment ? "Nothing here yet. Upload files or make a folder with the + button; every Guest sees what you add." : "Nothing here yet. Upload files or make a folder with the + button."}
      row={(entry) => (
        <Row
          key={entry.id}
          entry={entry}
          selected={selected?.has(entry.id)}
          onOpen={() => {
            if (selecting) return onSelect((set) => toggled(set ?? new Set(), entry.id));
            if (entry.folder) return onOpenFolder(entry);
            ops.open(storedOf(entry), entry.protected, entry.name);
          }}
          session={here}
          actions={
            selecting ? undefined : (
              <EntryActions
                session={here}
                entry={entry}
                inCompartment={inCompartment}
                each={each}
                ops={ops}
                onMove={() => onMove([entry])}
                onCopy={() => onCopy([entry])}
                onDelete={() => onDelete([entry])}
              />
            )
          }
        />
      )}
    />
  );
}
