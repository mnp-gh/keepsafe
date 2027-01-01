import { DriveSheets } from "./DriveSheets";
import { FileInputs } from "./FileInputs";
import { FolderHeader } from "./FolderHeader";
import { FolderView } from "./FolderView";
import type { Session } from "./gateway";
import { More } from "./More";
import { PasskeyOffer } from "./PasskeyUnlock";
import { Playback } from "./Playback";
import { Progress } from "./Progress";
import { SharedList } from "./Shared";
import { SelectionBar, TabBar } from "./TabBar";
import { Trash } from "./Trash";
import { Icon, Notices } from "./ui";
import { useShell } from "./useShell";

export function Drive(props: { session: Session; onLocked: () => void; onLoggedOut: () => void; offer?: string; onOffered: () => void }) {
  return (
    <Notices>
      <Shell session={props.session} onLocked={props.onLocked} onLoggedOut={props.onLoggedOut} />
      {props.offer && props.session.role === "owner" && <PasskeyOffer session={props.session} phrase={props.offer} onDone={props.onOffered} />}
    </Notices>
  );
}

/** A floating + button. */
function Fab({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button className="fab" aria-label={label} onClick={onClick}>
      <Icon name="plus" />
    </button>
  );
}

function Shell({ session, onLocked, onLoggedOut }: { session: Session; onLocked: () => void; onLoggedOut: () => void }) {
  const { owner, selected, setSelected, selecting, chosen, sheets, trail, here, atList, browsingFiles, batch, passwords, uploads, downloads, listed, files, nearPhoto, changes, at } = useShell(session);
  const { tab, folder, space } = trail;
  const { listing, partial } = listed;
  const { playing } = files;
  return (
    <>
      <FolderHeader
        entries={listing.data}
        partial={partial}
        selecting={selecting}
        chosen={chosen.length}
        browsingFiles={browsingFiles}
        trail={tab === "drive" || tab === "shared" ? trail.trail : null}
        onSelect={setSelected}
      />
      <main className="page">
        {atList && tab === "shared" && <SharedList session={session} onOpen={trail.openCompartment} />}
        {browsingFiles && (
          <FolderView
            here={here}
            name={folder.name}
            inCompartment={!!space}
            listed={listed}
            selected={selected}
            selecting={selecting}
            onSelect={setSelected}
            onOpenFolder={trail.open}
            each={batch.each}
            ops={files.ops}
            onMove={sheets.setMoving}
            onCopy={sheets.setCopying}
            onDelete={changes.remove}
          />
        )}
        {tab === "trash" && <Trash session={session} />}
        {tab === "more" && <More session={session} onLocked={onLocked} onLoggedOut={onLoggedOut} kept={passwords.kept} onClearKept={() => passwords.setKept([])} />}
      </main>
      {browsingFiles && !selecting && <Fab label="Upload or make a folder" onClick={() => sheets.setAdding(true)} />}
      {atList && tab === "shared" && owner && <Fab label="New Compartment" onClick={() => sheets.setMaking(true)} />}
      <FileInputs uploads={uploads} />
      <Progress uploads={uploads} full={batch.full} working={batch.working} trashing={changes.trashing} gathering={downloads.gathering} downloading={downloads.downloading} />
      {selecting ? (
        <SelectionBar
          chosen={chosen}
          owner={owner}
          downloading={!!downloads.downloading}
          onMove={() => sheets.setMoving(chosen)}
          onCopy={() => sheets.setCopying(chosen)}
          onDownload={() => downloads.downloadAll(chosen, folder.name)}
          onDelete={() => (changes.remove(chosen), setSelected(new Set()))}
        />
      ) : (
        <TabBar owner={owner} tab={tab} onSwitch={trail.switchTab} />
      )}
      <DriveSheets
        sheets={sheets}
        at={at}
        player={playing && <Playback playing={playing} image={nearPhoto(playing.media[playing.at])} readable={passwords.readable} onPlay={files.setPlaying} />}
      />
    </>
  );
}
