import { fileState, keptLines, namesOf, storedOn, type FileEntry, type FileState, type Holding, type Session } from "./gateway";
import { useStatus, useStored } from "./queries";
import { Icon, SealMark, Sheet, formatSize, sealWords } from "./ui";

function about(entry: FileEntry, state: FileState): string {
  if (state === "staged") return "Saved on the Gateway, and waiting to go to your accounts.";
  if (state === "less") return "Stored, but not yet with the protection you chose. It gets there in the background, once enough accounts have room.";
  if (entry.archive) return "Archived: kept as a single copy on the archive account, where it moves in the background.";
  if (entry.cold) return "Cold: kept as a single copy on the archive account, where it moves in the background. Opening it brings it back.";
  return "On your accounts.";
}

/** How a file is kept (#662): its state, its protection, the accounts that hold it, and the Mirror. The Owner's only. */
export function KeptSheet({ session, entry, onClose }: { session: Session; entry: FileEntry; onClose: () => void }) {
  const state = fileState(entry);
  const stored = useStored(session, entry, state !== "staged");
  const names = namesOf(useStatus().data?.accounts);
  return (
    <Sheet title={entry.name} onClose={onClose}>
      <div className="sheet-list">
        <div className="sheet-item setting" role="group" aria-label="State">
          <SealMark state={state} />
          <span className="sheet-text">
            {sealWords[state]}
            <span className="sheet-reason">{about(entry, state)}</span>
          </span>
        </div>
        {!!stored.data?.kept?.length && (
          <div className="sheet-item setting" role="group" aria-label="Protection">
            <Icon name="file" size={20} />
            <span className="sheet-text">
              Protection
              {keptLines(stored.data, state === "less").map((line) => (
                <span key={line} className="sheet-reason">
                  {line}
                </span>
              ))}
            </span>
          </div>
        )}
        {state !== "staged" && !stored.isError && <StoredOn held={stored.data?.held} file names={names} />}
        {entry.mirror && (
          <div className="sheet-item setting" role="group" aria-label="Mirror">
            <Icon name="mirror" size={20} />
            <span className="sheet-text">
              Mirrored
              <span className="sheet-reason">Its folder is copied to the Mirror too.</span>
            </span>
          </div>
        )}
      </div>
    </Sheet>
  );
}

/** The accounts that hold an Entry, and what each holds (#470). */
export function StoredOn({ held, file, names }: { held: Record<string, Holding> | undefined; file: boolean; names: (id: string) => string }) {
  return (
    <div className="sheet-item setting" role="group" aria-label="Stored on">
      <Icon name="accounts" size={20} />
      <span className="sheet-text">
        Stored on
        {(held ? storedOn(held, file, formatSize, names) : ["Looking…"]).map((line) => (
          <span key={line} className="sheet-reason">
            {line}
          </span>
        ))}
      </span>
    </div>
  );
}
