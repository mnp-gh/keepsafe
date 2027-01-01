import type { Entry } from "./gateway";
import { Icon } from "./ui";
import type { Tab } from "./useTrail";

/** In Select mode, what can be done with the selected entries. */
export function SelectionBar(props: {
  chosen: Entry[];
  owner: boolean;
  downloading: boolean;
  onMove: () => void;
  onCopy: () => void;
  onDownload: () => void;
  onDelete: () => void;
}) {
  const { chosen, owner, downloading, onMove, onCopy, onDownload, onDelete } = props;
  return (
    <nav className="tabs" aria-label="Selection">
      <button className="tab" disabled={!chosen.length} onClick={onMove}>
        Move
      </button>
      {owner && (
        <button className="tab" disabled={!chosen.length} onClick={onCopy}>
          Copy
        </button>
      )}
      <button className="tab" disabled={!chosen.length || downloading} onClick={onDownload}>
        Download
      </button>
      <button className="tab danger" disabled={!chosen.length} onClick={onDelete}>
        <Icon name="trash" />
        Delete
      </button>
    </nav>
  );
}

const ownerTabs = [
  ["drive", "folder", "Drive"],
  ["shared", "compartment", "Shared"],
  ["trash", "trash", "Trash"],
  ["more", "more", "More"],
] as const;

const guestTabs = [
  ["shared", "compartment", "Files"],
  ["trash", "trash", "Trash"],
  ["more", "more", "More"],
] as const;

/** The Drive's tabs: a Guest's Shared tab is called Files, and a Guest has no Drive tab. */
export function TabBar({ owner, tab, onSwitch }: { owner: boolean; tab: Tab; onSwitch: (tab: Tab) => void }) {
  return (
    <nav className="tabs" aria-label="Main">
      {(owner ? ownerTabs : guestTabs).map(([name, icon, label]) => (
        <button key={name} className="tab" aria-current={tab === name ? "page" : undefined} onClick={() => onSwitch(name)}>
          <Icon name={icon} />
          {label}
        </button>
      ))}
    </nav>
  );
}
