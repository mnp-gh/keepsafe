// The Unlocked app: the Drive, Trash and More tabs, and every action on
// an Entry.
import { useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Camera } from "./Camera";
import { plaintextSize, protectedSize, type Source } from "./crypto/keepsafe";
import { download } from "./download";
import { GatewayError, type Entry, type OnClash, type Protection, type Session, type Version } from "./gateway";
import { More } from "./More";
import { PasswordSheet, type PasswordQuestion } from "./Password";
import { Player } from "./Player";
import { plaintext, protect, unlockFile, type Stored } from "./protection";
import { makeThumbnail, mediaType, thumbnailURL } from "./thumbnails";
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

/** What rows and sheets can ask of the Drive for a file. */
interface FileOps {
  /** Opens a Version: media plays, anything else downloads; save always downloads. */
  open: (stored: Stored, isProtected: boolean, name: string, save?: boolean) => void;
  /** Adds, changes or removes a file's File Password, saving a new Version. */
  password: (entry: Entry, change: "add" | "change" | "remove") => void;
}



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
  const [password, setPassword] = useState<PasswordQuestion | null>(null);
  const [playing, setPlaying] = useState<{ name: string; type: string; source: Source } | null>(null);
  const [camera, setCamera] = useState<{ password?: string } | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const pickedPassword = useRef<string>(undefined); // the File Password for the files being picked, if any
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

  /** Asks for a File Password to set or to open a file with; null means cancelled. */
  const askPassword = (kind: PasswordQuestion["kind"], name: string, wrong = false) =>
    new Promise<string | null>((resolve) =>
      setPassword({
        kind,
        name,
        wrong,
        answer: (given, copied) => {
          setPassword(null);
          copied?.then(
            () => notice({ text: "Your File Password is in the clipboard. Save it somewhere safe." }),
            () => notice({ text: "Couldn't copy your File Password. Write it down now: it can't be recovered." }),
          );
          resolve(given);
        },
      }),
    );

  /** A Version's plaintext, asking for its File Password if it has one; null if cancelled. */
  async function readable(stored: Stored, isProtected: boolean, name: string): Promise<Source | null> {
    if (!isProtected) return plaintext(session, stored);
    const protection = await unlockFile(session, stored, (wrong) => askPassword("open", name, wrong));
    return protection && plaintext(session, stored, protection);
  }

  const ops: FileOps = {
    open: async (stored, isProtected, name, save = false) => {
      try {
        const source = await readable(stored, isProtected, name);
        if (!source) return;
        const type = !save && mediaType(name);
        if (type) return setPlaying({ name, type, source });
        notice({ text: `Downloading ${name}…` });
        await download(source, name);
      } catch (err) {
        notice({ text: `${name}: ${explain(err)}` });
      }
    },
    password: async (entry, change) => {
      try {
        const stored = { entry: entry.id, version: entry.version!, size: entry.size };
        const source = await readable(stored, entry.protected, entry.name);
        if (!source) return;
        let protection: Protection | undefined;
        if (change !== "remove") {
          const given = await askPassword("set", entry.name);
          if (!given) return;
          protection = protect(session, given);
        }
        const size = protection ? protectedSize(source.size) : source.size;
        await each([entry], [], async () => {
          setUpload({ name: entry.name, sent: 0, size, left: 1 });
          const created = await session.upload(
            source,
            { parent: "", name: entry.name, size, entry: entry.id, base: entry.version, on_clash: "", protected: !!protection },
            (sent) => setUpload((upload) => upload && { ...upload, sent }),
            protection,
          );
          notice({
            text: created.conflict
              ? `${entry.name} changed elsewhere, so this was saved as a Conflict Copy.`
              : `${entry.name} ${change === "remove" ? "no longer has a File Password" : "is protected"}. Earlier Versions keep their old protection for 30 days.`,
          });
        });
      } catch (err) {
        notice({ text: `${entry.name}: ${explain(err)}` });
      } finally {
        setUpload(null);
      }
    },
  };

  /** Uploads files, each protected by password if one is given. */
  async function uploadFiles(files: File[], password?: string) {
    const parent = parentID(folder.id);
    let done = 0;
    await each(files, ["replace", "keep_both", "skip"], async (file, onClash) => {
      // Every protected file gets its own header and salt, so its keys are its own.
      const protection = password ? protect(session, password) : undefined;
      const size = protection ? protectedSize(file.size) : file.size;
      setUpload({ name: file.name, sent: 0, size, left: files.length - done });
      const thumbnail = protection ? undefined : await makeThumbnail(file);
      const created = await session.upload(
        file,
        { parent, name: file.name, size, on_clash: onClash, protected: !!protection, thumbnail },
        (sent) => setUpload((upload) => upload && { ...upload, sent }),
        protection,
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
                  ops.open({ entry: entry.id, version: entry.version!, size: entry.size }, entry.protected, entry.name);
                }}
                session={session}
                actions={selecting ? undefined : <EntryActions session={session} entry={entry} each={each} ops={ops} onMove={() => setMoving([entry])} onDelete={() => remove([entry])} />}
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
      <input ref={picker} type="file" multiple hidden onChange={(event) => (uploadFiles([...event.target.files!], pickedPassword.current), (event.target.value = ""))} />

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
        <AddSheet
          title={`Add to ${folder.name}`}
          onClose={() => setAdding(false)}
          onUpload={(protect) => {
            setAdding(false);
            pickedPassword.current = undefined;
            if (!protect) return picker.current!.click();
            askPassword("set", "these files").then((given) => {
              if (!given) return;
              pickedPassword.current = given;
              picker.current!.click(); // still within the tap that set the password
            });
          }}
          onCamera={(protect) => {
            setAdding(false);
            if (!protect) return setCamera({});
            askPassword("set", "what you take").then((given) => given && setCamera({ password: given }));
          }}
          onFolder={(name) =>
            each([{ name }], ["keep_both", "skip"], (item, onClash) => session.call("POST", `/entries/${folder.id}/folders`, { name: item.name, on_clash: onClash }))
          }
        />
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
      {password && <PasswordSheet question={password} />}
      {playing && <Player {...playing} onClose={() => setPlaying(null)} />}
      {camera && (
        <Camera
          protected={!!camera.password}
          onCapture={(file) => {
            setCamera(null);
            uploadFiles([file], camera.password);
          }}
          onClose={() => setCamera(null)}
        />
      )}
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

function Row({ entry, session, selected, onOpen, actions }: { entry: Entry; session: Session; selected?: boolean; onOpen: () => void; actions?: React.ReactNode }) {
  const meta = entry.folder
    ? [entry.mirror && "Mirrored"]
    : [
        entry.protected && "File Password", // first, so a narrow row cuts the date rather than this
        formatSize(entry.protected ? plaintextSize(entry.size) : entry.size),
        formatDate(entry.trashed ?? entry.modified),
        entry.name.includes("(Conflict Copy") && "Conflict Copy",
      ];
  return (
    <li className="row" aria-selected={selected}>
      <button className="row-main" onClick={onOpen} aria-pressed={selected}>
        {selected !== undefined && <span className="tick">{selected && <Icon name="check" size={18} />}</span>}
        {entry.thumbnail ? <Thumbnail session={session} entry={entry} /> : <Icon name={entry.folder ? "folder" : "file"} />}
        <span className="row-text">
          <span className="row-name">{entry.name}</span>
          <span className="row-meta">
            {entry.protected && <Icon name="lock" size={13} />}
            {meta.filter(Boolean).join(" · ") || "Folder"}
          </span>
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

/** A row's thumbnail; the file icon until it loads, or if it can't. */
function Thumbnail({ session, entry }: { session: Session; entry: Entry }) {
  const thumbnail = useQuery({
    queryKey: ["thumbnail", entry.id, entry.version],
    // shortcut: object URLs are never revoked, about 20 KB each; revoke on eviction if folders grow huge.
    queryFn: async () => thumbnailURL(await session.thumbnail(entry.id, entry.version!)),
    staleTime: Infinity,
    retry: false,
  });
  if (!thumbnail.data) return <Icon name="file" />;
  return <img className="thumb" src={thumbnail.data} alt="" width={40} height={40} />;
}

type Each = <T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>) => Promise<void>;

function EntryActions({ session, entry, each, ops, onMove, onDelete }: { session: Session; entry: Entry; each: Each; ops: FileOps; onMove: () => void; onDelete: () => void }) {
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
              <button className="sheet-item" onClick={() => (close(), ops.open({ entry: entry.id, version: entry.version!, size: entry.size }, entry.protected, entry.name, true))}>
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
            {!entry.folder &&
              (entry.protected ? (
                <>
                  <button className="sheet-item" onClick={() => (close(), ops.password(entry, "change"))}>
                    Change File Password
                  </button>
                  <button className="sheet-item" onClick={() => (close(), ops.password(entry, "remove"))}>
                    Remove File Password
                  </button>
                </>
              ) : (
                <button className="sheet-item" onClick={() => (close(), ops.password(entry, "add"))}>
                  Add File Password
                </button>
              ))}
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
      {sheet === "versions" && <Versions session={session} entry={entry} ops={ops} onClose={close} />}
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

/** Upload, Camera and Folder, with one switch that puts a File Password on what is uploaded or taken. */
function AddSheet({
  title,
  onClose,
  onUpload,
  onCamera,
  onFolder,
}: {
  title: string;
  onClose: () => void;
  onUpload: (protect: boolean) => void;
  onCamera: (protect: boolean) => void;
  onFolder: (name: string) => void;
}) {
  const [protect, setProtect] = useState(false);
  const [naming, setNaming] = useState(false);
  return (
    <Sheet title={title} onClose={onClose}>
      {naming ? (
        <NameForm label="Folder name" initial="" action="Make folder" onSubmit={(name) => (onClose(), onFolder(name))} onCancel={onClose} />
      ) : (
        <>
          <label className="check add-protect">
            <input type="checkbox" checked={protect} onChange={(event) => setProtect(event.target.checked)} />
            <Icon name="lock" size={20} />
            Protect with a File Password
          </label>
          <div className="add-actions">
            <button className="add-action" onClick={() => onUpload(protect)}>
              <Icon name="upload" size={28} />
              Upload
            </button>
            <button className="add-action" onClick={() => onCamera(protect)}>
              <Icon name="camera" size={28} />
              Camera
            </button>
            <button className="add-action" disabled={protect} onClick={() => setNaming(true)}>
              <Icon name="newFolder" size={28} />
              Folder
            </button>
          </div>
        </>
      )}
    </Sheet>
  );
}

function Versions({ session, entry, ops, onClose }: { session: Session; entry: Entry; ops: FileOps; onClose: () => void }) {
  const client = useQueryClient();
  const notice = useNotice();
  const versions = useQuery({
    queryKey: ["versions", entry.id],
    queryFn: async () => (await session.call<{ versions: Version[] }>("GET", `/entries/${entry.id}/versions`))!.versions.reverse(),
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
            session={session}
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
