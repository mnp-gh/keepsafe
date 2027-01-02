// Small pieces every screen uses: icons, the seal, sheets and notices.
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import type { FileState } from "./gateway";

const paths = {
  folder: <path d="M3 6.5h6l2 2h10v10H3zM3 10.5h18" />,
  file: <path d="M6 3h8l4 4v14H6zM14 3v4h4M9 12h6M9 15.5h6" />,
  lock: <path d="M5 10.5h14v10H5zM8 10.5V7.5a4 4 0 0 1 8 0v3M12 14.5V17" />,
  unlock: <path d="M5 10.5h14v10H5zM8 10.5V7.5a4 4 0 0 1 7.7-1.5M12 14.5V17" />,
  more: <path d="M5.5 12h.01M12 12h.01M18.5 12h.01" strokeWidth="3" />,
  trash: <path d="M4 7h16M9 7V4.5h6V7M6.5 7l1 13h9l1-13M10 11v5M14 11v5" />,
  plus: <path d="M12 5v14M5 12h14" strokeWidth="2" />,
  check: <path d="M5 12.5l4.5 4.5L19 7.5" strokeWidth="2" />,
  back: <path d="M15 5l-7 7 7 7" />,
  chevron: <path d="M9 5l7 7-7 7" />,
  up: <path d="M5 15l7-7 7 7" />,
  down: <path d="M5 9l7 7 7-7" />,
  accounts: <path d="M4 5h16v5H4zM4 14h16v5H4zM7.5 7.5h.01M7.5 16.5h.01" />,
  mirror: <path d="M9 12a4.5 4.5 0 1 1 0 .01M15 12a4.5 4.5 0 1 1 0 .01" />,
  flip: <path d="M4 9a8 8 0 0 1 14-3l2 2M20 15a8 8 0 0 1-14 3l-2-2M20 4v4h-4M4 20v-4h4" />,
  upload: <path d="M12 15V4M7.5 8.5L12 4l4.5 4.5M4 14v6h16v-6" />,
  download: <path d="M12 4v11M7.5 10.5L12 15l4.5-4.5M4 14v6h16v-6" />,
  rename: <path d="M4 20h4L19 9l-4-4L4 16zM13 7l4 4" />,
  move: <path d="M3 6.5h6l2 2h10v10H3zM8.5 13.5h7M13 11l2.5 2.5L13 16" />,
  copy: <path d="M8 8h11v12H8zM5 16V4h11" />,
  versions: <path d="M4.5 12a7.5 7.5 0 1 0 2.2-5.3M4 4v3.5h3.5M12 8v4l3 2" />,
  camera: <path d="M3 8h4l2-3h6l2 3h4v11H3zM12 16.5a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7z" />,
  archive: <path d="M3.5 5h17v4h-17zM5 9v10h14V9M10 13h4" />,
  cold: <path d="M12 3v18M4.2 7.5l15.6 9M4.2 16.5l15.6-9M9.5 4.5L12 6l2.5-1.5M14.5 19.5L12 18l-2.5 1.5M4.2 10.4L6.8 9l-.1-2.9M19.8 13.6L17.2 15l.1 2.9M6.7 17.9l.1-2.9-2.6-1.4M17.3 6.1l-.1 2.9 2.6 1.4" />,
  newFolder: <path d="M3 6.5h6l2 2h10v10H3zM12 11v5M9.5 13.5h5" />,
  uploadFolder: <path d="M3 6.5h6l2 2h10v10H3zM12 16.5v-5M9.5 14l2.5-2.5 2.5 2.5" />,
  // A strongbox: a Compartment, the part of the drive the Owner shares.
  compartment: <path d="M4 5.5h16v14H4zM4 9.5h16M12 16a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM12 16v1.5" />,
};

export type IconName = keyof typeof paths;

export function Icon({ name, size = 24 }: { name: IconName; size?: number }) {
  return (
    <svg className="icon" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      {paths[name]}
    </svg>
  );
}

const loops = [0, 30, 60, 90, 120, 150];

export const sealWords: Record<FileState, string> = { staged: "Staged", less: "Less protected", stored: "Stored" };

/** The guilloche rosette: whole once Stored, every other loop while less protected than chosen (#662), dashed while Staged. */
export function SealMark({ state }: { state: FileState }) {
  return (
    <svg className={`seal-mark seal-${state}`} width="20" height="20" viewBox="0 0 20 20" fill="none" stroke="currentColor" aria-hidden="true">
      <circle cx="10" cy="10" r="9.4" />
      {loops
        .filter((_, i) => state !== "less" || i % 2 === 0)
        .map((turn) => (
          <ellipse key={turn} cx="10" cy="10" rx="8" ry="3.2" transform={`rotate(${turn} 10 10)`} />
        ))}
    </svg>
  );
}

/** The rosette with its word. */
export function Seal({ state }: { state: FileState }) {
  return (
    <span className="seal">
      <SealMark state={state} />
      {sealWords[state]}
    </span>
  );
}

/** A bottom sheet on a phone, a centred dialog on a wide screen; closes on Escape or a tap outside. */
export function Sheet({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (!dialog.current?.open) dialog.current?.showModal();
  }, []);
  return (
    <dialog
      ref={dialog}
      className="sheet"
      aria-label={title}
      onClose={onClose}
      onClick={(event) => event.target === dialog.current && dialog.current.close()}
    >
      {/* Focus starts on the title, so a tap doesn't land on the first action. */}
      <h2 className="sheet-title" tabIndex={-1} autoFocus>
        {title}
      </h2>
      {children}
    </dialog>
  );
}

/** A sheet asking yes or no; the yes button names its action. */
/**
 * Asks before an action. An action that waits on the Gateway returns its
 * promise: the button then reads working ("Emptying…") until it settles, and
 * only then does the sheet close (#440).
 */
export function Confirm(props: {
  title: string;
  body: ReactNode;
  action: string;
  working?: string;
  dismiss?: string;
  danger?: boolean;
  onConfirm: () => unknown;
  onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const confirm = () => {
    const done = props.onConfirm();
    if (!(done instanceof Promise)) return props.onClose();
    setBusy(true);
    done.finally(props.onClose);
  };
  return (
    <Sheet title={props.title} onClose={props.onClose}>
      <p className="sheet-body">{props.body}</p>
      <div className="sheet-actions">
        <button className="button" onClick={props.onClose} disabled={busy}>
          {props.dismiss ?? "Cancel"}
        </button>
        <button className={props.danger ? "button danger" : "button primary"} onClick={busy ? undefined : confirm} aria-busy={busy}>
          {busy ? (props.working ?? `${props.action}…`) : props.action}
        </button>
      </div>
    </Sheet>
  );
}

interface Notice {
  text: string;
  action?: { label: string; run: () => void };
}

const NoticeContext = createContext<(notice: Notice) => void>(() => {});

/** Shows one short notice at a time above the tab bar, read out by screen readers. */
export function Notices({ children }: { children: ReactNode }) {
  const [notice, setNotice] = useState<Notice | null>(null);
  useEffect(() => {
    if (!notice) return;
    const timer = setTimeout(() => setNotice(null), 6000);
    return () => clearTimeout(timer);
  }, [notice]);
  return (
    <NoticeContext.Provider value={setNotice}>
      {children}
      <div className="notice" role="status" aria-live="polite">
        {notice && (
          <>
            <span>{notice.text}</span>
            {notice.action && (
              <button className="link" onClick={() => (notice.action!.run(), setNotice(null))}>
                {notice.action.label}
              </button>
            )}
          </>
        )}
      </div>
    </NoticeContext.Provider>
  );
}

export const useNotice = () => useContext(NoticeContext);

const sizes = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });

export function formatSize(bytes: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  for (; bytes >= 1000 && unit < units.length - 1; unit++) bytes /= 1000;
  return `${sizes.format(bytes)} ${units[unit]}`;
}

/** A size in GB, 2^30 bytes each, or MB below one GB, as More gives the accounts' figures. */
export function formatStorage(bytes: number): string {
  if (bytes >= 2 ** 30) return `${(bytes / 2 ** 30).toLocaleString(undefined, { maximumFractionDigits: 1 })} GB`;
  if (bytes > 0 && bytes < 2 ** 20) return "under 1 MB";
  return `${Math.floor(bytes / 2 ** 20).toLocaleString()} MB`;
}

/** A speed in MB/s with one decimal, 2^20 bytes each, or KB/s below 0.1 MB/s, so a slow one never shows as 0 (#632). */
export function formatSpeed(bytes: number): string {
  if (bytes < 2 ** 20 / 10) return `${Math.max(1, Math.round(bytes / 2 ** 10))} KB/s`;
  return `${sizes.format(bytes / 2 ** 20)} MB/s`;
}

export function formatDate(iso?: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  const sameYear = date.getFullYear() === new Date().getFullYear();
  return date.toLocaleDateString(undefined, sameYear ? { day: "numeric", month: "short" } : { day: "numeric", month: "short", year: "numeric" });
}

/** The words for an error the Owner can act on. */
export function explain(err: unknown): string {
  const status = (err as { status?: number }).status;
  const message = (err as Error).message ?? String(err);
  switch (status) {
    case 507:
      return "The Gateway is catching up. Try again in a little while.";
    case 503:
      return "The Gateway is still loading the drive. Try again in a moment.";
    case 400:
      return message.includes("name") ? "That name can't be used: it must not be empty, . or .., contain / or hidden control characters, or run past 255 bytes." : message;
    case 403:
      return "Only the Owner, or the Guest who added it, can do that.";
    case 404:
      return "That item is gone. It may have been moved or deleted elsewhere.";
    case 409:
      return "That change doesn't fit the drive, such as moving a folder into itself.";
    case 410:
      return "This Version's content is missing from storage.";
    case 502:
      return "The Gateway couldn't reach storage. Try again.";
  }
  return message;
}

/** The intaglio band: the wordmark (or lead in its place, as Select All), the Gateway's state in words, and whatever the screen adds. */
export function Header({ locked, lead, actions, children }: { locked?: boolean; lead?: ReactNode; actions?: ReactNode; children?: ReactNode }) {
  return (
    <header className="band">
      <div className="band-bar">
        {lead ?? <span className="wordmark">Obsignet</span>}
        {actions}
        {locked !== undefined && (
          <span className="lock-state">
            <Icon name={locked ? "lock" : "unlock"} size={20} />
            {locked ? "Locked" : "Unlocked"}
          </span>
        )}
      </div>
      {children}
    </header>
  );
}

export function Fingerprint({ value }: { value: string }) {
  // Groups never break apart, so the Owner can compare them by eye.
  const groups = value.split("-");
  return (
    <code className="fingerprint">
      {groups.map((group, i) => (
        <span key={i}>{i < groups.length - 1 ? `${group}-` : group}</span>
      ))}
    </code>
  );
}
