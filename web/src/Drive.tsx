// The Unlocked app: the Drive, Trash and More tabs, and every action on
// an Entry.
import { useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { download } from "./download";
import { GatewayError, type Entry, type OnClash, type Session } from "./gateway";
import { More } from "./More";
import { Confirm, Header, Icon, Notices, Seal, Sheet, explain, formatDate, formatSize, useNotice } from "./ui";

type Tab = "drive" | "trash" | "more";
interface Crumb {
  id: string; // "root" for the drive's root
  name: string;
}

/** A clash prompt waiting for the Owner's answer. */
interface ClashQuestion {
  name: string;
  choices: OnClash[];
  remaining: number; // other items in the batch that may clash too
  answer: (choice: OnClash | null, all: boolean) => void;
}

const parentID = (id: string) => (id === "root" ? "" : id);

export function Drive({ session, onLocked, onLoggedOut }: { session: Session; onLocked: () => void; onLoggedOut: () => void }) {
  return (
    <Notices>
      <Shell session={session} onLocked={onLocked} onLoggedOut={onLoggedOut} />
    </Notices>
  );
}

function Shell({ session, onLocked, onLoggedOut }: { session: Session; onLocked: () => void; onLoggedOut: () => void }) {
  const [tab, setTab] = useState<Tab>("drive");
  const [trail, setTrail] = useState<Crumb[]>([{ id: "root", name: "Drive" }]);
  const [selected, setSelected] = useState<Set<string> | null>(null); // null outside Select mode
  const [clash, setClash] = useState<ClashQuestion | null>(null);
  const [full, setFull] = useState(false); // the Gateway answered 507 and nothing has saved since
  const [moving, setMoving] = useState<Entry[] | null>(null);
  const [adding, setAdding] = useState(false);
  const [upload, setUpload] = useState<{ name: string; sent: number; size: number; left: number } | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const client = useQueryClient();
  const notice = useNotice();
  const folder = trail[trail.length - 1];

  // Folders are history entries carrying only their ID; names stay in memory, so a reload starts at the root.
  useEffect(() => {
    if (location.hash) history.replaceState(null, "", location.pathname);
    const back = () => {
      const id = location.hash.match(/^#\/f\/(.+)$/)?.[1] ?? "root";
      setTrail((trail) => {
        const at = trail.findIndex((crumb) => crumb.id === id);
        return at >= 0 ? trail.slice(0, at + 1) : trail.slice(0, 1);
      });
      setSelected(null);
    };
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);

  function open(entry: Entry) {
    history.pushState(null, "", `#/f/${entry.id}`);
    setTrail((trail) => [...trail, { id: entry.id, name: entry.name }]);
    setTab("drive");
  }

  const refresh = () => client.invalidateQueries();

  /** Asks how to settle a name clash; null means stop. */
  const ask = (name: string, choices: OnClash[], remaining: number) =>
    new Promise<{ choice: OnClash | null; all: boolean }>((resolve) =>
      setClash({ name, choices, remaining, answer: (choice, all) => (setClash(null), resolve({ choice, all })) }),
    );

  /**
   * Runs one change per item, asking on a clash. A choice for "all" answers
   * every later clash in the batch.
   */
  async function each<T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>) {
    let always: OnClash | null = null;
    for (const [i, item] of items.entries()) {
      try {
        try {
          await run(item, always ?? "");
          setFull(false);
        } catch (err) {
          if (!(err instanceof GatewayError && err.clash)) throw err;
          const { choice, all } = await ask(item.name, choices, items.length - i - 1);
          if (!choice) break;
          if (all) always = choice;
          await run(item, choice);
          setFull(false);
        }
      } catch (err) {
        if (err instanceof GatewayError && err.full) {
          setFull(true);
          break;
        }
        notice({ text: `${item.name}: ${explain(err)}` });
        if (err instanceof GatewayError && err.locked) break;
      }
    }
    refresh();
  }

  async function uploadFiles(files: File[]) {
    const parent = parentID(folder.id);
    let done = 0;
    await each(files, ["replace", "keep_both", "skip"], async (file, onClash) => {
      setUpload({ name: file.name, sent: 0, size: file.size, left: files.length - done });
      const created = await session.upload(file, { parent, name: file.name, size: file.size, on_clash: onClash }, (sent) =>
        setUpload((upload) => upload && { ...upload, sent }),
      );
      if (created.conflict) notice({ text: `${file.name} changed elsewhere, so it was saved as a Conflict Copy.` });
      done++;
    });
    setUpload(null);
  }

  async function remove(entries: Entry[]) {
    for (const entry of entries) await session.call("DELETE", `/entries/${entry.id}`).catch((err) => notice({ text: `${entry.name}: ${explain(err)}` }));
    refresh();
    notice({
      text: entries.length === 1 ? `${entries[0].name} moved to Trash` : `${entries.length} items moved to Trash`,
      action: {
        label: "Undo",
        run: () =>
          Promise.all(entries.map((entry) => session.call("POST", `/entries/${entry.id}/restore`)))
            .catch((err) => notice({ text: explain(err) }))
            .finally(refresh),
      },
    });
  }

  const listing = useQuery({ queryKey: ["children", folder.id], queryFn: () => session.list(`/entries/${folder.id}/children`), enabled: tab === "drive" });
  const selecting = selected !== null && tab === "drive";
  const chosen = (listing.data ?? []).filter((entry) => selected?.has(entry.id));

  return (
    <>
      <Header
        locked={false}
        actions={
          tab === "drive" && (
            <button className="band-action" onClick={() => setSelected(selecting ? null : new Set())}>
              {selecting ? "Done" : "Select"}
            </button>
          )
        }
      >
        {tab === "drive" && (
          <nav className="crumbs" aria-label="Folders">
            {trail.map((crumb, i) =>
              i === trail.length - 1 ? (
                <b key={crumb.id} aria-current="page">
                  {crumb.name}
                </b>
              ) : (
                <span key={crumb.id}>
                  <button className="crumb" onClick={() => history.go(i - trail.length + 1)}>
                    {crumb.name}
                  </button>
                  <span aria-hidden="true">›</span>
                </span>
              ),
            )}
          </nav>
        )}
      </Header>

      <main className="page">
        {tab === "drive" && (
          <Listing
            title={folder.name}
            query={listing}
            empty="Nothing here yet. Upload files or make a folder with the + button."
            row={(entry) => (
              <Row
                key={entry.id}
                entry={entry}
                selected={selected?.has(entry.id)}
                onOpen={() => {
                  if (selecting) return setSelected((set) => new Set(set!.has(entry.id) ? [...set!].filter((id) => id !== entry.id) : [...set!, entry.id]));
                  if (entry.folder) return open(entry);
                  notice({ text: `Downloading ${entry.name}…` });
                  download(session, entry.id, entry.version!, entry.name, entry.size).catch((err) => notice({ text: `${entry.name}: ${explain(err)}` }));
                }}
                actions={selecting ? undefined : <EntryActions session={session} entry={entry} each={each} onMove={() => setMoving([entry])} onDelete={() => remove([entry])} />}
              />
            )}
          />
        )}
        {tab === "trash" && <Trash session={session} />}
        {tab === "more" && <More session={session} onLocked={onLocked} onLoggedOut={onLoggedOut} />}
      </main>

      {tab === "drive" && !selecting && (
        <button className="fab" aria-label="Upload or make a folder" onClick={() => setAdding(true)}>
          <Icon name="plus" />
        </button>
      )}
      <input ref={picker} type="file" multiple hidden onChange={(event) => (uploadFiles([...event.target.files!]), (event.target.value = ""))} />

      {full && !upload && (
        <section className="upload full" role="status">
          The Gateway is catching up and has no room for new files yet. Try again in a little while.
        </section>
      )}
      {upload && (
        <section className="upload" aria-label="Upload progress">
          <span>
            Uploading <b>{upload.name}</b>
            {upload.left > 1 && <span className="quiet"> and {upload.left - 1} more</span>}
          </span>
          <span className="number">{upload.size ? Math.floor((upload.sent / upload.size) * 100) : 100}%</span>
          <progress max={upload.size || 1} value={upload.sent} aria-label={`${upload.name} uploaded`} />
        </section>
      )}

      {selecting ? (
        <nav className="tabs" aria-label="Selection">
          <button className="tab" disabled={!chosen.length} onClick={() => setMoving(chosen)}>
            Move <span className="number">{chosen.length || ""}</span>
          </button>
          <button className="tab danger" disabled={!chosen.length} onClick={() => (remove(chosen), setSelected(new Set()))}>
            <Icon name="trash" />
            Delete <span className="number">{chosen.length || ""}</span>
          </button>
        </nav>
      ) : (
        <nav className="tabs" aria-label="Main">
          {(
            [
              ["drive", "folder", "Drive"],
              ["trash", "trash", "Trash"],
              ["more", "more", "More"],
            ] as const
          ).map(([name, icon, label]) => (
            <button key={name} className="tab" aria-current={tab === name ? "page" : undefined} onClick={() => setTab(name)}>
              <Icon name={icon} />
              {label}
            </button>
          ))}
        </nav>
      )}

      {adding && (
        <Sheet title={`Add to ${folder.name}`} onClose={() => setAdding(false)}>
          <div className="sheet-list">
            <button className="sheet-item" onClick={() => (setAdding(false), picker.current!.click())}>
              Upload files
            </button>
            <NewFolder
              onCreate={(name) =>
                each([{ name }], ["keep_both", "skip"], (item, onClash) => session.call("POST", `/entries/${folder.id}/folders`, { name: item.name, on_clash: onClash }))
              }
              onDone={() => setAdding(false)}
            />
          </div>
        </Sheet>
      )}
      {moving && (
        <MovePicker
          session={session}
          count={moving.length}
          onClose={() => setMoving(null)}
          onPick={(target) => {
            const entries = moving;
            setMoving(null);
            setSelected(null);
            each(entries, ["keep_both", "skip"], (entry, onClash) => session.call("POST", `/entries/${entry.id}/move`, { parent: parentID(target), on_clash: onClash }));
          }}
        />
      )}
      {clash && <ClashPrompt question={clash} />}
    </>
  );
}

function Listing({ title, query, empty, row }: { title: string; query: UseQueryResult<Entry[]>; empty: string; row: (entry: Entry) => React.ReactNode }) {
  return (
    <>
      <h1 className="section">
        {title}
        {query.data && <span className="number">{query.data.length}</span>}
      </h1>
      {query.isPending && (
        <ul className="rows" aria-busy="true" aria-label="Loading">
          {[0, 1, 2, 3].map((i) => (
            <li key={i} className="row skeleton" />
          ))}
        </ul>
      )}
      {query.isError && (
        <p className="error" role="alert">
          {explain(query.error)}{" "}
          <button className="link" onClick={() => query.refetch()}>
            Try again
          </button>
        </p>
      )}
      {query.data?.length === 0 && <p className="quiet empty">{empty}</p>}
      {!!query.data?.length && <ul className="rows">{query.data.map(row)}</ul>}
    </>
  );
}

function Row({ entry, selected, onOpen, actions }: { entry: Entry; selected?: boolean; onOpen: () => void; actions?: React.ReactNode }) {
  const meta = entry.folder
    ? [entry.mirror && "Mirrored"]
    : [formatSize(entry.size), formatDate(entry.trashed ?? entry.modified), entry.name.includes("(Conflict Copy") && "Conflict Copy"];
  return (
    <li className="row" aria-selected={selected}>
      <button className="row-main" onClick={onOpen} aria-pressed={selected}>
        {selected !== undefined && <span className="tick">{selected && <Icon name="check" size={18} />}</span>}
        <Icon name={entry.folder ? "folder" : "file"} />
        <span className="row-text">
          <span className="row-name">{entry.name}</span>
          <span className="row-meta">{meta.filter(Boolean).join(" · ") || "Folder"}</span>
        </span>
        {entry.mirror && (
          <span className="mirror" title="Mirrored">
            <Icon name="mirror" size={16} />
          </span>
        )}
        {!entry.folder && <Seal state={entry.state} />}
      </button>
      {actions}
    </li>
  );
}

type Each = <T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>) => Promise<void>;

function EntryActions({ session, entry, each, onMove, onDelete }: { session: Session; entry: Entry; each: Each; onMove: () => void; onDelete: () => void }) {
  const [sheet, setSheet] = useState<"menu" | "rename" | "versions" | null>(null);
  const client = useQueryClient();
  const notice = useNotice();
  const close = () => setSheet(null);

  async function mirror() {
    close();
    await session
      .call(entry.mirror ? "DELETE" : "PUT", `/entries/${entry.id}/mirror`)
      .then(() => notice({ text: entry.mirror ? `${entry.name} is no longer mirrored` : `${entry.name} is marked for the Mirror` }), (err) => notice({ text: explain(err) }));
    client.invalidateQueries();
  }

  return (
    <>
      <button className="row-more" aria-label={`Actions for ${entry.name}`} onClick={() => setSheet("menu")}>
        <Icon name="more" />
      </button>
      {sheet === "menu" && (
        <Sheet title={entry.name} onClose={close}>
          <div className="sheet-list">
            {!entry.folder && (
              <button className="sheet-item" onClick={() => (close(), download(session, entry.id, entry.version!, entry.name, entry.size).catch((err) => notice({ text: explain(err) })))}>
                Download
              </button>
            )}
            <button className="sheet-item" onClick={() => setSheet("rename")}>
              Rename
            </button>
            <button className="sheet-item" onClick={() => (close(), onMove())}>
              Move
            </button>
            {!entry.folder && (
              <button className="sheet-item" onClick={() => setSheet("versions")}>
                Versions
              </button>
            )}
            {entry.folder && (
              <button className="sheet-item" onClick={mirror}>
                {entry.mirror ? "Stop mirroring" : "Mirror this folder"}
              </button>
            )}
            <button className="sheet-item danger" onClick={() => (close(), onDelete())}>
              Move to Trash
            </button>
          </div>
        </Sheet>
      )}
      {sheet === "rename" && (
        <Sheet title={`Rename ${entry.name}`} onClose={close}>
          <NameForm
            label="New name"
            initial={entry.name}
            action="Rename"
            onSubmit={(name) => (close(), each([{ name }], ["keep_both", "skip"], (item, onClash) => session.call("POST", `/entries/${entry.id}/rename`, { name: item.name, on_clash: onClash })))}
            onCancel={close}
          />
        </Sheet>
      )}
      {sheet === "versions" && <Versions session={session} entry={entry} onClose={close} />}
    </>
  );
}

function NameForm({ label, initial, action, onSubmit, onCancel }: { label: string; initial: string; action: string; onSubmit: (name: string) => void; onCancel: () => void }) {
  const [name, setName] = useState(initial);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const dot = initial.lastIndexOf(".");
    input.current?.setSelectionRange(0, dot > 0 ? dot : initial.length);
  }, [initial]);
  return (
    <form className="name-form" onSubmit={(event) => (event.preventDefault(), onSubmit(name.trim()))}>
      <label htmlFor="name">{label}</label>
      <input id="name" ref={input} value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" />
      <div className="sheet-actions">
        <button type="button" className="button" onClick={onCancel}>
          Cancel
        </button>
        <button className="button primary" disabled={!name.trim() || name === initial}>
          {action}
        </button>
      </div>
    </form>
  );
}

function NewFolder({ onCreate, onDone }: { onCreate: (name: string) => void; onDone: () => void }) {
  const [naming, setNaming] = useState(false);
  if (!naming)
    return (
      <button className="sheet-item" onClick={() => setNaming(true)}>
        New folder
      </button>
    );
  return <NameForm label="Folder name" initial="" action="Make folder" onSubmit={(name) => (onDone(), onCreate(name))} onCancel={onDone} />;
}

function Versions({ session, entry, onClose }: { session: Session; entry: Entry; onClose: () => void }) {
  const client = useQueryClient();
  const notice = useNotice();
  const versions = useQuery({
    queryKey: ["versions", entry.id],
    queryFn: async () => (await session.call<{ versions: { id: string; size: number; added: string; state: "stored" | "staged" }[] }>("GET", `/entries/${entry.id}/versions`))!.versions.reverse(),
  });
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
              <span className="row-meta">{formatSize(version.size)}</span>
            </span>
            <Seal state={version.state} />
            <span className="version-actions">
              <button className="button small" onClick={() => download(session, entry.id, version.id, entry.name, version.size).catch((err) => notice({ text: explain(err) }))}>
                Download
              </button>
              {i > 0 && (
                <button
                  className="button small"
                  onClick={() =>
                    session
                      .call("POST", `/entries/${entry.id}/versions/${version.id}/restore`)
                      .then(() => (notice({ text: `Restored the Version from ${formatDate(version.added)}` }), onClose()), (err) => notice({ text: explain(err) }))
                      .finally(() => client.invalidateQueries())
                  }
                >
                  Restore
                </button>
              )}
            </span>
          </li>
        ))}
      </ul>
      <p className="quiet">Versions are kept for 30 days.</p>
    </Sheet>
  );
}

function MovePicker({ session, count, onPick, onClose }: { session: Session; count: number; onPick: (folder: string) => void; onClose: () => void }) {
  const [trail, setTrail] = useState<Crumb[]>([{ id: "root", name: "Drive" }]);
  const here = trail[trail.length - 1];
  const folders = useQuery({ queryKey: ["children", here.id], queryFn: () => session.list(`/entries/${here.id}/children`) });
  return (
    <Sheet title={`Move ${count === 1 ? "1 item" : `${count} items`} to…`} onClose={onClose}>
      <div className="picker-head">
        {trail.length > 1 && (
          <button className="icon-button" aria-label="Up one folder" onClick={() => setTrail(trail.slice(0, -1))}>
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
          Move here
        </button>
      </div>
    </Sheet>
  );
}

const clashWords: Record<OnClash, string> = { "": "", replace: "Replace", keep_both: "Keep Both", skip: "Skip" };

function ClashPrompt({ question }: { question: ClashQuestion }) {
  const [all, setAll] = useState(false);
  return (
    <Sheet title="Name already used" onClose={() => question.answer(null, false)}>
      <p className="sheet-body">
        Something called <b>{question.name}</b> is already here.
        {question.choices.includes("replace") && " Replace keeps the old one as a Version for 30 days."}
      </p>
      {question.remaining > 0 && (
        <label className="check">
          <input type="checkbox" checked={all} onChange={(event) => setAll(event.target.checked)} />
          Apply to the remaining <span className="number">{question.remaining}</span>
        </label>
      )}
      <div className="sheet-actions">
        {question.choices.map((choice) => (
          <button key={choice} className={choice === "keep_both" ? "button primary" : "button"} onClick={() => question.answer(choice, all)}>
            {clashWords[choice]}
          </button>
        ))}
      </div>
    </Sheet>
  );
}

function Trash({ session }: { session: Session }) {
  const client = useQueryClient();
  const notice = useNotice();
  const [confirm, setConfirm] = useState<{ title: string; body: string; action: string; run: () => Promise<unknown> } | null>(null);
  const trash = useQuery({ queryKey: ["trash"], queryFn: () => session.list("/trash") });
  const act = (run: () => Promise<unknown>) => run().catch((err) => notice({ text: explain(err) })).finally(() => client.invalidateQueries());

  return (
    <>
      <Listing
        title="Trash"
        query={trash}
        empty="Trash is empty. Deleted files wait here for 30 days before they are gone for good."
        row={(entry) => (
          <Row
            key={entry.id}
            entry={entry}
            onOpen={() => act(() => session.call("POST", `/entries/${entry.id}/restore`).then(() => notice({ text: `${entry.name} restored` })))}
            actions={
              <button
                className="row-more"
                aria-label={`Delete ${entry.name} permanently`}
                onClick={() =>
                  setConfirm({
                    title: `Delete ${entry.name} permanently?`,
                    body: "It can't be restored afterwards, not even with the Recovery Phrase.",
                    action: "Delete permanently",
                    run: () => session.call("POST", `/entries/${entry.id}/purge`),
                  })
                }
              >
                <Icon name="trash" />
              </button>
            }
          />
        )}
      />
      {!!trash.data?.length && (
        <>
          <p className="quiet">Tap an item to restore it. Items are kept for 30 days.</p>
          <button
            className="button danger wide"
            onClick={() =>
              setConfirm({
                title: "Empty the Trash?",
                body: `${trash.data.length} items will be deleted permanently. They can't be restored afterwards.`,
                action: "Empty Trash",
                run: () => session.call("DELETE", "/trash"),
              })
            }
          >
            Empty Trash
          </button>
        </>
      )}
      {confirm && <Confirm {...confirm} danger onConfirm={() => act(confirm.run)} onClose={() => setConfirm(null)} />}
    </>
  );
}
