import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { children } from "./api";
import type { Listed, Session } from "./gateway";
import { keys, useCompartments } from "./queries";
import { Icon, Sheet, explain } from "./ui";
import type { Crumb } from "./useTrail";

/** Picks a folder of one space: Move's and Copy's destination. onUp leaves the space's root. */
export function FolderPicker(props: {
  session: Session;
  spaceKey: string;
  root: string;
  title: string;
  action: string;
  onPick: (folder: string) => void;
  onClose: () => void;
  onUp?: () => void;
}) {
  const { session, spaceKey, root, title, action, onPick, onClose, onUp } = props;
  const [trail, setTrail] = useState<Crumb[]>([{ id: "root", name: root }]);
  const here = trail[trail.length - 1];
  const folders = useQuery({ queryKey: keys.children(spaceKey, here.id), queryFn: () => children(session, here.id), select: (listed: Listed) => listed.entries });
  const up = trail.length > 1 ? () => setTrail(trail.slice(0, -1)) : onUp;
  return (
    <Sheet title={title} onClose={onClose}>
      <div className="picker-head">
        {up && (
          <button className="icon-button" aria-label={trail.length > 1 ? "Up one folder" : "Back to the spaces"} onClick={up}>
            <Icon name="back" />
          </button>
        )}
        <b>{here.name}</b>
      </div>
      <ul className="rows picker">
        {folders.data
          ?.filter((entry) => entry.folder)
          .map((entry) => (
            <li key={entry.id} className="row">
              <button className="row-main" onClick={() => setTrail([...trail, { id: entry.id, name: entry.name }])}>
                <Icon name="folder" />
                <span className="row-text">
                  <span className="row-name">{entry.name}</span>
                </span>
                <Icon name="chevron" size={20} />
              </button>
            </li>
          ))}
      </ul>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" onClick={() => onPick(here.id)}>
          {action}
        </button>
      </div>
    </Sheet>
  );
}

/** Picks where a copy goes: another space first (the drive or a Compartment), then a folder in it. */
export function CopyPicker(props: {
  session: Session;
  from?: string;
  count: number;
  onPick: (target: { space?: string; name: string; folder: string }) => void;
  onClose: () => void;
}) {
  const { session, from, count, onPick, onClose } = props;
  const spaces = useCompartments(session);
  const [target, setTarget] = useState<{ space?: string; name: string } | null>(null);
  const title = `Copy ${count === 1 ? "1 item" : `${count} items`} to…`;
  if (target)
    return (
      <FolderPicker
        session={session.in(target.space)}
        spaceKey={target.space ?? "drive"}
        root={target.name}
        title={title}
        action="Copy here"
        onUp={() => setTarget(null)}
        onPick={(folder) => onPick({ ...target, folder })}
        onClose={onClose}
      />
    );
  const choices = [...(from ? [{ space: undefined, name: "Drive" }] : []), ...(spaces.data ?? []).filter((c) => c.id !== from).map((c) => ({ space: c.id, name: c.name }))];
  return (
    <Sheet title={title} onClose={onClose}>
      {spaces.isPending && <p className="quiet">Loading…</p>}
      {spaces.isError && <p className="error">{explain(spaces.error)}</p>}
      {spaces.data && !choices.length && <p className="sheet-body quiet">There is nowhere else to copy to yet. Make a Compartment on the Shared tab first.</p>}
      <ul className="rows picker">
        {choices.map((choice) => (
          <li key={choice.space ?? "drive"} className="row">
            <button className="row-main" onClick={() => setTarget(choice)}>
              <Icon name={choice.space ? "compartment" : "folder"} />
              <span className="row-text">
                <span className="row-name">{choice.name}</span>
              </span>
              <Icon name="chevron" size={20} />
            </button>
          </li>
        ))}
      </ul>
      <p className="quiet">Copies are made in the background, without decrypting anything. Files still uploading are left out.</p>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
      </div>
    </Sheet>
  );
}
