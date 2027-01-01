import { useState, type ReactNode } from "react";
import { NameForm } from "./AddSheet";
import { renameEntry } from "./api";
import type { Each } from "./batch";
import { plaintextSize } from "./crypto/obsignet";
import { accountLabel, namesOf, placeable, schemeName, storedOn, type Account, type Entry, type Holding, type OneCopyRule, type Scheme, type Session } from "./gateway";
import { storedOf } from "./protection";
import { facts } from "./Row";
import { useProtection, useRestoreVersion, useSetArchived, useSetMirror, useSetNeverCold, useSetOneCopy, useSetOneCopyWhere, useStatus, useStored, useVersions } from "./queries";
import { Barred, sameEmail } from "./Shared";
import { Icon, Seal, Sheet, explain, formatDate, formatSize, useNotice, type IconName } from "./ui";
import type { FileOps } from "./useFileOps";
import { useFlip } from "./useFlip";

function barred(session: Session, entry: Entry): string {
  if (session.role === "owner" || sameEmail(entry.added_by, session.identity)) return "";
  return entry.added_by ? `Only ${entry.added_by} or the Owner can change this.` : "Only the Owner can change this.";
}

export function EntryActions(props: {
  session: Session;
  entry: Entry;
  each: Each;
  ops: FileOps;
  onMove: () => void;
  onCopy: () => void;
  onDelete: () => void;
}) {
  const { session, entry, each, ops, onMove, onCopy, onDelete } = props;
  const [sheet, setSheet] = useState<"menu" | "rename" | "versions" | "where" | "unarchive" | null>(null);
  const reason = barred(session, entry);
  const theirs = (icon: IconName, label: string, run: () => void, danger?: boolean) =>
    reason ? <Barred key={label} icon={icon} label={label} reason={reason} danger={danger} /> : action(icon, label, run, danger);
  const close = () => setSheet(null);
  const owner = session.role === "owner";
  const protection = useProtection(session, session.space, entry.folder && owner);
  const mirror = useFlip(!!entry.mirror, useSetMirror(session, entry).mutateAsync);
  const oneCopy = useFlip(!!entry.one_copy, useSetOneCopy(session, entry).mutateAsync);
  const setArchived = useSetArchived(session, entry);
  const archived = useFlip(!!entry.archive, (on) => setArchived.mutateAsync({ on }));
  const turnOff = (leave: boolean) => setArchived.mutateAsync({ on: false, leave });
  const neverCold = useFlip(!!entry.never_cold, useSetNeverCold(session, entry).mutateAsync);
  const showMirror = entry.folder && owner;
  const scheme = entry.folder && owner && protection.data && protection.data.offered.length > 0 ? protection.data.scheme : undefined;
  const stored = useStored(session, entry, sheet === "menu");
  const accounts = useStatus({ enabled: (sheet === "menu" || sheet === "where" || sheet === "unarchive") && owner });
  const accountNames = namesOf(accounts.data?.accounts);
  const archive = showMirror && session.space === "drive" ? accounts.data?.accounts?.find((account) => account.archive) : undefined;
  const archiving = archive && { name: accountLabel(archive), on: archived.on, pending: archived.pending, flip: () => (archived.on ? setSheet("unarchive") : archived.flip()) };
  const coldTier = archive && accounts.data?.cold_months ? { months: accounts.data.cold_months, flip: neverCold } : undefined;
  const coding = oneCopy.on ? "as a single copy" : scheme ? `coded ${schemeName(scheme)}` : "like the rest of the drive";
  return (
    <>
      <button className="row-more" aria-label={`Actions for ${entry.name}`} onClick={() => setSheet("menu")}>
        <Icon name="more" />
      </button>
      {sheet === "menu" && (
        <Sheet title={entry.name} onClose={close}>
          <p className="sheet-facts">
            {entry.protected && <Icon name="lock" size={13} />}
            {facts(entry)}
            {entry.folder && !!entry.versions_size && entry.versions_size !== entry.size && ` · ${formatSize(entry.versions_size)} with old Versions`}
          </p>
          <div className="sheet-list">
            {action("download", "Download", () =>
              (close(), entry.folder ? ops.downloadAll([entry], entry.name) : ops.open(storedOf(entry), entry.protected, entry.name, true)),
            )}
            {theirs("rename", "Rename", () => setSheet("rename"))}
            {theirs("move", "Move", () => (close(), onMove()))}
            {session.role === "owner" ? (
              action("copy", "Copy to…", () => (close(), onCopy()))
            ) : (
              <Barred icon="copy" label="Copy to…" reason="Only the Owner copies between the drive and Compartments." />
            )}
            {!entry.folder && action("versions", "Versions", () => setSheet("versions"))}
            {!entry.folder &&
              (entry.protected ? (
                <>
                  {theirs("lock", "Change File Password", () => (close(), ops.password(entry, "change")))}
                  {theirs("unlock", "Remove File Password", () => (close(), ops.password(entry, "remove")))}
                </>
              ) : (
                theirs("lock", "Add File Password", () => (close(), ops.password(entry, "add")))
              ))}
            {!stored.isError && <StoredOn held={stored.data} file={!entry.folder} names={accountNames} />}
            <EntrySettings entry={entry} showMirror={showMirror} mirror={mirror} scheme={scheme} oneCopy={oneCopy} archive={archiving} cold={coldTier} names={accountNames} onWhere={() => setSheet("where")} />
            {theirs("trash", "Move to Trash", () => (close(), onDelete()), true)}
          </div>
        </Sheet>
      )}
      {sheet === "rename" && <RenameSheet session={session} entry={entry} each={each} onClose={close} />}
      {sheet === "versions" && <Versions session={session} entry={entry} ops={ops} onClose={close} />}
      {sheet === "unarchive" && archiving && <UnarchiveSheet entry={entry} archive={archiving.name} coding={coding} turnOff={turnOff} onClose={close} />}
      {sheet === "where" && <WhereSheet session={session} entry={entry} accounts={(accounts.data?.accounts ?? []).filter((account) => placeable(account) && !account.draining)} onClose={close} />}
    </>
  );
}

function RenameSheet({ session, entry, each, onClose }: { session: Session; entry: Entry; each: Each; onClose: () => void }) {
  return (
    <Sheet title={`Rename ${entry.name}`} onClose={onClose}>
      <NameForm
        label="New name"
        initial={entry.name}
        action="Rename"
        onSubmit={(name) => (onClose(), each([{ name }], ["keep_both", "skip"], (item, onClash) => renameEntry(session, entry.id, item.name, onClash), { working: `Renaming ${entry.name}…` }))}
        onCancel={onClose}
      />
    </Sheet>
  );
}

function Versions({ session, entry, ops, onClose }: { session: Session; entry: Entry; ops: FileOps; onClose: () => void }) {
  const notice = useNotice();
  const versions = useVersions(session, entry);
  const restore = useRestoreVersion(session, entry);
  const restoring = restore.isPending ? restore.variables : null;
  return (
    <Sheet title={`Versions of ${entry.name}`} onClose={onClose}>
      {versions.isPending && <p className="quiet">Loading…</p>}
      {versions.isError && <p className="error">{explain(versions.error)}</p>}
      <ul className="rows">
        {versions.data?.map((version, i) => (
          <li key={version.id} className="row version">
            <span className="row-text">
              <span className="row-name">
                {new Date(version.added).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
                {i === 0 && <span className="quiet"> · current</span>}
              </span>
              <span className="row-meta">
                {version.protected && <Icon name="lock" size={13} />}
                {version.protected && "File Password · "}
                {formatSize(version.protected ? plaintextSize(version.size) : version.size)}
              </span>
            </span>
            <Seal state={version.state} />
            <span className="version-actions">
              <button className="button small" onClick={() => ops.open({ entry: entry.id, version: version.id, size: version.size }, version.protected, entry.name, true)}>
                Download
              </button>
              {i > 0 && session.role === "owner" && (
                <button
                  className="button small"
                  aria-busy={restoring === version.id}
                  onClick={() =>
                    restoring === null &&
                    restore
                      .mutateAsync(version.id)
                      .then(() => (notice({ text: `Restored the Version from ${formatDate(version.added)}` }), onClose()), (err) => notice({ text: explain(err) }))
                  }
                >
                  {restoring === version.id ? "Restoring…" : "Restore"}
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
      <p className="quiet">Versions are kept for 30 days.{session.role !== "owner" && " Only the Owner can restore an earlier one."}</p>
    </Sheet>
  );
}

function action(icon: IconName, label: string, run: () => void, danger?: boolean) {
  return (
    <button key={label} className={danger ? "sheet-item danger" : "sheet-item"} onClick={run}>
      <Icon name={icon} size={20} />
      {label}
    </button>
  );
}

function StoredOn({ held, file, names }: { held: Record<string, Holding> | undefined; file: boolean; names: (id: string) => string }) {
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

type Flip = ReturnType<typeof useFlip>;

type Archiving = { name: string; on: boolean; pending: boolean; flip: () => void };

function EntrySettings(props: {
  entry: Entry;
  showMirror: boolean;
  mirror: Flip;
  scheme: Scheme | undefined;
  oneCopy: Flip;
  archive: Archiving | undefined;
  cold: { months: number; flip: Flip } | undefined;
  names: (id: string) => string;
  onWhere: () => void;
}) {
  const { entry, showMirror, mirror, scheme, oneCopy, archive, cold, names, onWhere } = props;
  const showOneCopy = scheme !== undefined;
  return (
    <>
      {(showMirror || showOneCopy) && <div className="sheet-group">Settings</div>}
      {showMirror && (
        <SwitchItem icon="mirror" label="Mirror" on={mirror.on} pending={mirror.pending} onFlip={mirror.flip}>
          {mirror.on ? "Copied to the Mirror, so losing a Storage Account doesn't lose it." : "Not copied to the Mirror."}
        </SwitchItem>
      )}
      {archive && (
        <SwitchItem icon="archive" label="Archive" on={archive.on} pending={archive.pending} onFlip={archive.flip}>
          {archive.on ? `Kept as a single copy on ${archive.name}, the archive account. Files already here move there in the background.` : "Kept on your other accounts, like the rest of the drive."}
        </SwitchItem>
      )}
      {cold && (
        <SwitchItem icon="cold" label="Never cold" on={cold.flip.on} pending={cold.flip.pending} onFlip={cold.flip.flip}>
          {cold.flip.on ? "Stays on your accounts however long it goes unopened." : `Files unopened for ${cold.months} months go cold, to the archive account.`}
        </SwitchItem>
      )}
      {showOneCopy && (
        <SwitchItem icon="file" label="Single copy of new files" on={oneCopy.on} pending={oneCopy.pending} onFlip={oneCopy.flip}>
          {archive?.on
            ? "Archive comes first while it's on."
            : oneCopy.on
              ? "Stored once, to save space. Losing that account loses them."
              : `Coded ${schemeName(scheme)}, like the rest of the drive.`}
        </SwitchItem>
      )}
      {showOneCopy && oneCopy.on && !archive?.on && (
        <button className="sheet-item setting" onClick={onWhere}>
          <Icon name="accounts" size={20} />
          <span className="sheet-text">
            Goes to
            <span className="sheet-reason">{oneCopyWhere(entry, names)}</span>
          </span>
          <Icon name="chevron" size={20} />
        </button>
      )}
    </>
  );
}

function UnarchiveSheet(props: { entry: Entry; archive: string; coding: string; turnOff: (leave: boolean) => Promise<unknown>; onClose: () => void }) {
  const { entry, archive, coding, turnOff, onClose } = props;
  const notice = useNotice();
  const [busy, setBusy] = useState(false);
  const choose = (leave: boolean) => {
    setBusy(true);
    turnOff(leave).then(
      () => (notice({ text: leave ? `Archive is off; archived files stay on ${archive}` : "Archive is off; archived files are moving back" }), onClose()),
      (err) => (setBusy(false), notice({ text: explain(err) })),
    );
  };
  const choices = [
    { leave: false, label: "Move them back", reason: `Onto your other accounts, ${coding}, in the background.` },
    { leave: true, label: "Leave them archived", reason: `What they hold now stays on ${archive}. New Versions go to your other accounts.` },
  ];
  return (
    <Sheet title="Turn off Archive?" onClose={onClose}>
      <p className="sheet-body quiet">New files in {entry.name} will go to your other accounts. What about the files already archived?</p>
      <div className="sheet-list">
        {choices.map((choice) => (
          <button key={choice.label} className="sheet-item" disabled={busy} aria-busy={busy} onClick={() => choose(choice.leave)}>
            <span className="sheet-text">
              {choice.label}
              <span className="sheet-reason">{choice.reason}</span>
            </span>
          </button>
        ))}
      </div>
      <div className="sheet-actions">
        <button className="button" onClick={onClose} disabled={busy}>
          Cancel
        </button>
      </div>
    </Sheet>
  );
}

function SwitchItem(props: { icon: IconName; label: string; on: boolean; pending: boolean; onFlip: () => void; children: ReactNode }) {
  const { icon, label, on, pending, onFlip, children } = props;
  return (
    <button className="sheet-item setting" role="switch" aria-checked={on} aria-busy={pending} onClick={onFlip}>
      <Icon name={icon} size={20} />
      <span className="sheet-text">
        {label}
        <span className="sheet-reason">{children}</span>
      </span>
      <span className="switch" aria-hidden="true" />
    </button>
  );
}

function oneCopyWhere(entry: Entry, names: (id: string) => string): string {
  const ticked = entry.one_copy_accounts?.map(names).join(", ");
  if (entry.one_copy_where === "spread") return `Spread evenly over ${ticked ?? "the accounts"}`;
  return ticked ? `${ticked}, in the account order` : "The highest account in the order with room";
}

function WhereSheet({ session, entry, accounts, onClose }: { session: Session; entry: Entry; accounts: Account[]; onClose: () => void }) {
  const notice = useNotice();
  const setting = useSetOneCopyWhere(session, entry);
  const busy = setting.isPending || setting.isSuccess;
  const [ticked, setTicked] = useState(() => (entry.one_copy_accounts ?? []).filter((id) => accounts.some((account) => account.id === id)));
  const [where, setWhere] = useState<OneCopyRule>(entry.one_copy_where ?? "order");
  const flip = (id: string) => setTicked(ticked.includes(id) ? ticked.filter((each) => each !== id) : [...ticked, id]);
  const save = () => setting.mutateAsync({ accounts: ticked, where }).then(onClose, (err) => notice({ text: explain(err) }));
  const among = ticked.length === 0 ? "account" : "checked account";
  const rules: { where: OneCopyRule; label: string; reason: string }[] = [
    { where: "order", label: "The account order", reason: `Each file goes to the highest ${among} in the order with room.` },
    { where: "spread", label: "Spread evenly", reason: `Each file goes to the ${among} holding the least.` },
  ];
  return (
    <Sheet title={`Where ${entry.name}'s files go`} onClose={onClose}>
      <p className="sheet-body quiet">For new files kept as a single copy. None checked means every account; when every checked one is full, files go to the others in the account order. Files already stored stay where they are.</p>
      <div className="sheet-list">
        <div className="sheet-group">Accounts</div>
        <div className="sheet-choices" role="group" aria-label="Accounts">
          {accounts.map((account) => {
            const on = ticked.includes(account.id);
            return (
              <button key={account.id} className="sheet-item" role="checkbox" aria-checked={on} disabled={busy} onClick={() => flip(account.id)}>
                <span className="sheet-text">{accountLabel(account)}</span>
                {on && <Icon name="check" size={20} />}
              </button>
            );
          })}
        </div>
        <div className="sheet-group">Among them</div>
        <div className="sheet-choices" role="radiogroup" aria-label="Among them">
          {rules.map((rule) => (
            <button key={rule.where} className="sheet-item" role="radio" aria-checked={rule.where === where} disabled={busy} onClick={() => setWhere(rule.where)}>
              <span className="sheet-text">
                {rule.label}
                <span className="sheet-reason">{rule.reason}</span>
              </span>
              {rule.where === where && <Icon name="check" size={20} />}
            </button>
          ))}
        </div>
      </div>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" disabled={busy} aria-busy={busy} onClick={save}>
          {busy ? "Saving…" : "Save"}
        </button>
      </div>
    </Sheet>
  );
}
