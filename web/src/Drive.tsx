// The Unlocked app: the Drive, Trash and More tabs, and every action on
// an Entry.
import { useQueries, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { makeZip } from "client-zip";
import { Camera } from "./Camera";
import { UPLOAD_PART_SIZE, overheadOf, plaintextSize, protectedSize, type Source } from "./crypto/obsignet";
import { download, downloadStream, play, sourceStream } from "./download";
import { accountLabel, Cancelled, GatewayError, ROOM_WAIT, byteBudget, alreadyThere, asking, clutter, folderFinder, folderMaker, namesOf, schemeName, sleep, status, storedOn, type Building, type Compartment, type Copied, type Account, type Entry, type Holding, type LeftAlone, type Listed, type OnClash, type Protection, type Session, type Version } from "./gateway";
import { More } from "./More";
import { KeptPasswords, PasswordSheet, UploadSheet, type Kept, type PasswordQuestion } from "./Password";
import { Player, imageURL } from "./Player";
import { Barred, NewCompartment, SharedList, sameEmail, useCompartments, useProtection } from "./Shared";
import { plaintext, protect, unlockFile, type Stored } from "./protection";
import { makeThumbnail, mediaType, thumbnailURL, videoThumbnail } from "./thumbnails";
import { Skipped, THUMBNAILS_AT_ONCE, THUMBNAILS_KEPT, keeper, queue } from "./thumbnailQueue";
import { Confirm, Header, Icon, Notices, Seal, Sheet, explain, formatDate, formatSize, useNotice, type IconName } from "./ui";
import { useWakeLock } from "./wakeLock";
import { useRowWindow } from "./rowWindow";
import { partName, zipParts, type ZipItem } from "./zipParts";
import { PasskeyOffer } from "./PasskeyUnlock";

type Tab = "drive" | "shared" | "trash" | "more";
interface Crumb {
  id: string; // "root" for a space's root
  name: string;
  space?: string; // on a Compartment's root: its ID
}

/** The first crumb of the Shared tab: its list of Compartments. */
const sharedCrumb: Crumb = { id: "shared", name: "Shared" };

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
  /** Downloads entries, folders with everything in them, as zips (#332). */
  downloadAll: (entries: Entry[], base: string) => void;
}

/**
 * How a batch of uploads is paced (#327): more files start while fewer than
 * files are in flight and they fit in bytes, each counting its current piece
 * (its size, at most one Upload Part). Photos run about 8 at once, videos
 * about 3, well under the Gateway's 128 MiB of Parts in flight.
 */
const UPLOAD_PACE = { files: 8, bytes: 48 << 20 };

export function Drive(props: { session: Session; onLocked: () => void; onLoggedOut: () => void; offer?: string; onOffered: () => void }) {
  return (
    <Notices>
      <Shell session={props.session} onLocked={props.onLocked} onLoggedOut={props.onLoggedOut} />
      {props.offer && props.session.role === "owner" && <PasskeyOffer session={props.session} phrase={props.offer} onDone={props.onOffered} />}
    </Notices>
  );
}

function Shell({ session, onLocked, onLoggedOut }: { session: Session; onLocked: () => void; onLoggedOut: () => void }) {
  const owner = session.role === "owner";
  // Back from Google after adding a Google Drive account (#431): More says how it went.
  const [tab, setTab] = useState<Tab>(owner && location.hash.startsWith("#account-") ? "more" : owner ? "drive" : "shared");
  const [driveTrail, setDriveTrail] = useState<Crumb[]>([{ id: "root", name: "Drive" }]);
  const [sharedTrail, setSharedTrail] = useState<Crumb[]>([sharedCrumb]);
  const [selected, setSelected] = useState<Set<string> | null>(null); // null outside Select mode
  const [clash, setClash] = useState<ClashQuestion | null>(null);
  const stopper = useRef<AbortController | null>(null); // cancels the upload batch under way (#325)
  const [stopping, setStopping] = useState(false); // asking whether to cancel a batch
  const [full, setFull] = useState(false); // the Gateway answered 507 and nothing has saved since: waiting for room
  const [moving, setMoving] = useState<Entry[] | null>(null);
  const [copying, setCopying] = useState<Entry[] | null>(null);
  const [making, setMaking] = useState(false); // naming a new Compartment
  const [adding, setAdding] = useState(false);
  // One file's upload, or a batch's: files and done count its files, sent and size its bytes (#323).
  const [upload, setUpload] = useState<{ name: string; sent: number; size: number; left: number; files?: number; done?: number } | null>(null);
  const [downloading, setDownloading] = useState<{ name: string; done: number; total: number; part?: string } | null>(null);
  const [gathering, setGathering] = useState(false); // listing the folders of a download
  const [trashing, setTrashing] = useState(0); // items on their way to the Trash
  const [password, setPassword] = useState<PasswordQuestion | null>(null);
  const [kept, setKept] = useState<Kept[]>([]); // File Passwords set this session, newest first; gone on Lock or reload
  const [seeingKept, setSeeingKept] = useState(false);
  const [playing, setPlaying] = useState<{ name: string; type: string; source: Source; media: Entry[]; at: number } | null>(null); // media: the folder's, when opened
  const [camera, setCamera] = useState(false);
  const [pending, setPending] = useState<File[] | null>(null); // picked or captured, waiting for the File Password choice
  const [fresh, setFresh] = useState<File[] | null>(null); // of pending, those not already here; null while checking
  const [preparing, setPreparing] = useState(false); // the picker is open: iOS copies every picked item before handing any over
  const picker = useRef<HTMLInputElement>(null);
  const folderPicker = useRef<HTMLInputElement>(null); // a whole folder, its subfolders kept (#319)
  useEffect(() => folderPicker.current?.setAttribute("webkitdirectory", ""), []);
  const near = useRef(new Map<string, Promise<string>>()); // photos read around the one open, by Entry and Version (#292)
  const client = useQueryClient();
  const notice = useNotice();
  useWakeLock(preparing || !!pending || !!upload || !!downloading);
  useEffect(() => {
    const back = new URLSearchParams(location.hash.slice(1));
    const added = back.get("account-added"), failed = back.get("account-error");
    if (added === null && failed === null) return;
    history.replaceState(null, "", location.pathname + location.search);
    notice({ text: added !== null ? `${added} added` : `Google Drive wasn't added: ${failed}. Try again from Add Google Drive.` });
  }, [notice]);
  useEffect(() => {
    const input = picker.current!;
    const cancelled = () => setPreparing(false);
    input.addEventListener("cancel", cancelled); // React doesn't pass on cancel from an input
    return () => input.removeEventListener("cancel", cancelled);
  }, []);
  const tabRef = useRef(tab);
  tabRef.current = tab;
  const browsing = tab === "shared" ? "shared" : "drive";
  const trail = browsing === "shared" ? sharedTrail : driveTrail;
  const setTrail = browsing === "shared" ? setSharedTrail : setDriveTrail;
  const folder = trail[trail.length - 1];
  const space = trail.find((crumb) => crumb.space); // the open Compartment's root, if any
  const spaceKey = space?.space ?? "drive";
  const here = useMemo(() => session.in(space?.space), [session, space?.space]); // the Files API of the open space
  const atList = browsing === "shared" && !space; // the Shared tab's list of Compartments
  const spaces = useCompartments(session);
  // In a secure Compartment, File Passwords seal in suite 2 too (#250).
  const secureHere = !!spaces.data?.find((each) => each.id === space?.space)?.secure;
  const uploadsAsk = useQuery({ queryKey: ["settings", spaceKey], queryFn: () => asking(here) });

  // A Guest with one Compartment goes straight into it.
  const enteredOnly = useRef(false);
  useEffect(() => {
    if (owner || enteredOnly.current || spaces.data?.length !== 1) return;
    enteredOnly.current = true;
    openCompartment(spaces.data[0]);
  }, [owner, spaces.data]);

  // Folders are history entries carrying only their ID; names stay in memory, so a reload starts at the root.
  useEffect(() => {
    if (location.hash) history.replaceState(null, "", location.pathname);
    const back = () => {
      const folderID = location.hash.match(/^#\/f\/(.+)$/)?.[1];
      const compartmentID = location.hash.match(/^#\/c\/(.+)$/)?.[1];
      const cut = (trail: Crumb[]) => {
        const at = trail.findIndex((crumb) => (folderID ? crumb.id === folderID : crumb.space === compartmentID));
        return at >= 0 ? trail.slice(0, at + 1) : trail.slice(0, 1);
      };
      (tabRef.current === "shared" ? setSharedTrail : setDriveTrail)(cut);
      setSelected(null);
    };
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);

  function open(entry: Entry) {
    history.pushState(null, "", `#/f/${entry.id}`);
    setTrail((trail) => [...trail, { id: entry.id, name: entry.name }]);
  }

  function openCompartment(compartment: Compartment) {
    history.pushState(null, "", `#/c/${compartment.id}`);
    setSharedTrail([sharedCrumb, { id: "root", name: compartment.name, space: compartment.id }]);
  }

  function switchTab(next: Tab) {
    setSelected(null);
    setTab(next);
  }

  const refresh = () => client.invalidateQueries();

  /** Asks how to settle a name clash; null means stop. */
  const ask = (name: string, choices: OnClash[], remaining: number) =>
    new Promise<{ choice: OnClash | null; all: boolean }>((resolve) =>
      setClash({ name, choices, remaining, answer: (choice, all) => (setClash(null), resolve({ choice, all })) }),
    );

  /**
   * Runs one change per item, asking on a clash one question at a time;
   * paced, several run at once while they fit (#323, #327). A choice for "all" answers every later clash in the
   * batch. When the Gateway has no room (507), it waits and tries the same
   * item again, however long it takes (#317).
   */
  async function each<T extends { name: string }>(
    items: T[],
    choices: OnClash[],
    run: (item: T, onClash: OnClash) => Promise<unknown>,
    pace?: { files: number; bytes: number; weight: (item: T) => number },
    signal?: AbortSignal, // cancelled: no more items start (#325)
  ) {
    let always: OnClash | null = null;
    let stopped = false;
    let next = 0;
    let questions: Promise<unknown> = Promise.resolve();
    const budget = byteBudget(pace?.bytes ?? 0);
    // One question on screen at a time; an answer for all answers those waiting too.
    const askAbout = (name: string) => {
      const answer = questions.then(() => (always ? { choice: always, all: true } : ask(name, choices, items.length - next)));
      questions = answer;
      return answer;
    };
    const roomFor = async (item: T, onClash: OnClash) => {
      for (;;) {
        try {
          await run(item, onClash);
          return setFull(false);
        } catch (err) {
          if (!(err instanceof GatewayError && err.full)) throw err;
          setFull(true);
          await sleep(ROOM_WAIT, signal);
          if (signal?.aborted) throw new Cancelled();
        }
      }
    };
    const worker = async () => {
      while (!stopped && !signal?.aborted && next < items.length) {
        const item = items[next++];
        const weight = pace?.weight(item) ?? 0;
        await budget.take(weight);
        try {
          if (signal?.aborted) break;
          try {
            await roomFor(item, always ?? "");
          } catch (err) {
            if (!(err instanceof GatewayError && err.clash)) throw err;
            const { choice, all } = await askAbout(item.name);
            if (!choice) {
              stopped = true; // cancelled: those already sent finish, no more start
              break;
            }
            if (all) always = choice;
            await roomFor(item, choice);
          }
        } catch (err) {
          if (err instanceof Cancelled) break;
          notice({ text: `${item.name}: ${explain(err)}` });
          if (err instanceof GatewayError && err.locked) stopped = true;
        } finally {
          budget.give(weight);
        }
      }
    };
    await Promise.all(Array.from({ length: Math.max(1, Math.min(pace?.files ?? 1, items.length)) }, worker));
    refresh();
  }

  /** Lists a File Password just set for names, and says whether it reached the clipboard. */
  function keep(names: string[], given: string, copied: Promise<void>) {
    setKept((earlier) => [...names.map((name) => ({ name, password: given })), ...earlier]);
    const action = { label: "See list", run: () => setSeeingKept(true) };
    copied.then(
      () => notice({ text: "Your File Password is in the clipboard. Save it somewhere safe.", action }),
      () => notice({ text: "Couldn't copy your File Password. Write it down now: it can't be recovered.", action }),
    );
  }

  /** Asks for a File Password to set or to open a file with; null means cancelled. */
  const askPassword = (kind: PasswordQuestion["kind"], name: string, wrong = false, skipAll?: () => void) =>
    new Promise<string | null>((resolve) =>
      setPassword({
        kind,
        name,
        wrong,
        answer: (given, copied) => {
          setPassword(null);
          if (given && copied) keep([name], given, copied);
          resolve(given);
        },
        skipAll: skipAll && (() => (setPassword(null), skipAll(), resolve(null))),
      }),
    );

  /** The open photo, or one beside it, read in the background; never one with a File Password, which would ask. */
  function nearPhoto(entry: Entry | undefined): Promise<string> | undefined {
    if (!entry || entry.protected || !mediaType(entry.name)?.startsWith("image")) return undefined;
    const key = `${entry.id}:${entry.version}`;
    let photo = near.current.get(key);
    if (!photo) {
      photo = imageURL(plaintext(here, { entry: entry.id, version: entry.version!, size: entry.size }), mediaType(entry.name)!);
      photo.catch(() => {}); // a neighbour that fails says so only if it's opened
      near.current.set(key, photo);
    }
    return photo;
  }

  // Keeps the photos either side of the open one ready, so a swipe shows the next at once; lets the rest go.
  useEffect(() => {
    const keep = new Set<string>();
    for (const by of [0, -1, 1]) {
      const entry = playing?.media[playing.at + by];
      if (nearPhoto(entry)) keep.add(`${entry!.id}:${entry!.version}`);
    }
    for (const [key, photo] of near.current)
      if (!keep.has(key)) {
        near.current.delete(key);
        photo.then(URL.revokeObjectURL, () => {});
      }
  }, [playing]);

  /** A Version's plaintext, asking for its File Password if it has one; null if cancelled. */
  async function readable(stored: Stored, isProtected: boolean, name: string, skipAll?: () => void): Promise<Source | null> {
    if (!isProtected) return plaintext(here, stored);
    const protection = await unlockFile(here, stored, (wrong) => askPassword("open", name, wrong, skipAll));
    return protection && plaintext(here, stored, protection);
  }

  const ops: FileOps = {
    open: async (stored, isProtected, name, save = false) => {
      try {
        const source = await readable(stored, isProtected, name);
        if (!source) return;
        const type = !save && mediaType(name);
        if (type) {
          const media = (listing.data ?? []).filter((entry) => !entry.folder && mediaType(entry.name));
          const at = media.findIndex((entry) => entry.id === stored.entry && entry.version === stored.version);
          return setPlaying(at < 0 ? { name, type, source, media: [], at: 0 } : { name, type, source, media, at });
        }
        notice({ text: `Downloading ${name}…` });
        await download(source, name);
      } catch (err) {
        notice({ text: `${name}: ${explain(err)}` });
      }
    },
    downloadAll: (entries, base) => downloadAll(entries, base),
    password: async (entry, change) => {
      try {
        const stored = { entry: entry.id, version: entry.version!, size: entry.size };
        const source = await readable(stored, entry.protected, entry.name);
        if (!source) return;
        let protection: Protection | undefined;
        if (change !== "remove") {
          const given = await askPassword("set", entry.name);
          if (!given) return;
          protection = await protect(session, given, secureHere);
        }
        const size = protection ? protectedSize(source.size, overheadOf(protection.header)) : source.size;
        await each([entry], [], async () => {
          setUpload({ name: entry.name, sent: 0, size, left: 1 });
          const created = await here.upload(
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

  // Picked files already here are left out before the upload is offered, so
  // its count is what will upload. uploadFiles checks each again as it goes.
  useEffect(() => {
    setFresh(null);
    if (!pending) return;
    let gone = false;
    notHere(pending).then(
      (files) => gone || setFresh(files),
      () => gone || setFresh(pending), // can't tell: offer them all
    );
    return () => void (gone = true);
  }, [pending]); // eslint-disable-line react-hooks/exhaustive-deps

  /** The files not already here, same name and size, in the folders they would go into. */
  async function notHere(files: File[]): Promise<File[]> {
    const parent = parentID(folder.id);
    const there = alreadyThere(here);
    const find = folderFinder(here);
    const overhead = secureHere ? 96 : 32; // a protected one is stored at its protected size
    const left: File[] = [];
    for (const file of files) {
      const into = await find(parent, file.webkitRelativePath.split("/").slice(0, -1));
      const at = into || "root";
      if (into === null || !((await there(at, file.name, file.size)) || (await there(at, file.name, protectedSize(file.size, overhead))))) left.push(file);
    }
    return left;
  }

  /**
   * Uploads files, each protected by password if one is given; one already
   * there, same name and size, is skipped. Files from a picked folder go
   * into the same folders under this one, made as needed.
   */
  async function uploadFiles(files: File[], password?: string) {
    const parent = parentID(folder.id);
    const there = alreadyThere(here);
    const folders = folderMaker(here);
    // A protected file is stored at its protected size: in a secure Compartment, with suite 2's overhead.
    const storedSize = (file: File) => (password ? protectedSize(file.size, secureHere ? 96 : 32) : file.size);
    const total = files.reduce((sum, file) => sum + storedSize(file), 0);
    const inFlight = new Map<File, number>(); // bytes sent of each file being uploaded
    let finished = 0; // bytes of files done or skipped
    let done = 0;
    let skipped = 0;
    const show = () => {
      let sent = finished;
      for (const bytes of inFlight.values()) sent += bytes;
      setUpload(files.length === 1 ? { name: files[0].name, sent, size: total, left: 1 } : { name: "", sent, size: total, left: files.length - done, files: files.length, done });
    };
    const finish = (file: File) => (inFlight.delete(file), (finished += storedSize(file)), done++, show());
    const stop = (stopper.current = new AbortController());
    show();
    await each(files, ["replace", "keep_both", "skip"], async (file, onClash) => {
      const stored = storedSize(file);
      const path = file.webkitRelativePath.split("/").slice(0, -1); // empty unless it came in a picked folder
      const into = path.length ? await folders(parent, path) : parent;
      if (await there(into || "root", file.name, stored)) {
        skipped++;
        return finish(file);
      }
      // Every protected file gets its own header and salt, so its keys are its own.
      const protection = password ? await protect(session, password, secureHere) : undefined;
      const size = protection ? protectedSize(file.size, overheadOf(protection.header)) : file.size;
      inFlight.set(file, 0);
      const thumbnail = protection ? undefined : await makeThumbnail(file);
      const created = await here.upload(
        file,
        { parent: into, name: file.name, size, on_clash: onClash, protected: !!protection, thumbnail },
        (sent, waiting) => (setFull(!!waiting), inFlight.set(file, sent), show()),
        protection,
        stop.signal,
      );
      if (created.conflict) notice({ text: `${file.name} changed elsewhere, so it was saved as a Conflict Copy.` });
      finish(file);
    }, { ...UPLOAD_PACE, weight: (file) => Math.min(storedSize(file), UPLOAD_PART_SIZE) }, stop.signal);
    stopper.current = null;
    setStopping(false);
    setFull(false);
    setUpload(null);
    if (stop.signal.aborted) notice({ text: done ? `Upload stopped. ${done === 1 ? "1 file is" : `${done.toLocaleString()} files are`} here; pick the same files to carry on.` : "Upload stopped." });
    if (skipped) notice({ text: `Skipped ${skipped === 1 ? "1 file" : `${skipped} files`} already here with the same name and size.` });
  }

  /** entries as zip items under prefix: each folder, then everything in it outside the Trash, empty ones kept. */
  async function gather(entries: Entry[], prefix = ""): Promise<ZipItem<Entry>[]> {
    const items: ZipItem<Entry>[] = [];
    for (const entry of entries) {
      if (!entry.folder) {
        items.push({ path: prefix + entry.name, size: entry.size, of: entry });
        continue;
      }
      items.push({ path: `${prefix}${entry.name}/`, of: entry });
      items.push(...(await gather(await here.list(`/entries/${entry.id}/children`), `${prefix}${entry.name}/`)));
    }
    return items;
  }

  /**
   * Saves entries, folders with everything in them, as zips named after
   * base: one, or parts of at most 4 GB that each open on their own (#332).
   * Files are read one at a time; a protected one asks for its File
   * Password, unless every protected one is being skipped.
   */
  async function downloadAll(entries: Entry[], base: string) {
    setGathering(true);
    let items: ZipItem<Entry>[];
    try {
      items = await gather(entries);
    } catch (err) {
      notice({ text: `${base}: ${explain(err)}` });
      return;
    } finally {
      setGathering(false);
    }
    const parts = zipParts(items);
    const total = items.filter((item) => item.size !== undefined).length;
    const leftOut: string[] = []; // protected files whose File Password wasn't given
    let skipping = false;
    let done = 0;
    for (const [i, part] of parts.entries()) {
      const zip = partName(base, i + 1, parts.length);
      async function* zipped() {
        for (const item of part) {
          const entry = item.of!;
          if (item.size === undefined) {
            yield { name: item.path, lastModified: entry.modified ? new Date(entry.modified) : new Date() };
            continue;
          }
          setDownloading({ name: entry.name, done, total, part: parts.length > 1 ? `part ${i + 1} of ${parts.length}` : undefined });
          done++;
          if (entry.protected && skipping) {
            leftOut.push(item.path);
            continue;
          }
          let source: Source | null;
          try {
            source = await readable({ entry: entry.id, version: entry.version!, size: entry.size }, entry.protected, entry.name, () => (skipping = true));
          } catch (err) {
            notice({ text: `${entry.name}: ${explain(err)}` });
            continue;
          }
          if (!source) leftOut.push(item.path);
          else yield { name: item.path, input: sourceStream(source), size: source.size, lastModified: entry.modified && new Date(entry.modified) };
        }
      }
      try {
        await downloadStream(makeZip(zipped()), zip);
      } catch (err) {
        notice({ text: `${zip}: ${explain(err)}` });
        break;
      }
    }
    setDownloading(null);
    if (leftOut.length) notice({ text: `Left out without their File Password: ${leftOut.length > 5 ? `${leftOut.slice(0, 5).join(", ")} and ${leftOut.length - 5} more` : leftOut.join(", ")}` });
  }

  /** Moves entries to the Trash in one request, each one it can, with Undo (#287). */
  async function remove(entries: Entry[]) {
    setTrashing(entries.length);
    try {
      const { failed } = (await here.call<LeftAlone>("POST", "/entries/trash", { entries: entries.map((entry) => entry.id) }))!;
      const moved = entries.filter((entry) => !failed.some((left) => left.entry === entry.id));
      const text = [moved.length > 0 && (moved.length === 1 ? `${moved[0].name} moved to Trash.` : `${moved.length} items moved to Trash.`), stayed(entries, failed)];
      notice({
        text: text.filter(Boolean).join(" "),
        action: moved.length
          ? {
              label: "Undo",
              run: () =>
                here
                  .call<LeftAlone>("POST", "/entries/restore", { entries: moved.map((entry) => entry.id) })
                  .then(
                    (answer) => answer!.failed.length && notice({ text: stayed(moved, answer!.failed) }),
                    (err) => notice({ text: explain(err) }),
                  )
                  .finally(refresh),
            }
          : undefined,
      });
    } catch (err) {
      notice({ text: explain(err) });
    } finally {
      setTrashing(0);
      refresh();
    }
  }

  /** Says which entries a bulk change left alone, and why the first one was. */
  function stayed(entries: Entry[], failed: LeftAlone["failed"]): string {
    if (!failed.length) return "";
    const status = { not_found: 404, forbidden: 403, refused: 409 }[failed[0].error];
    const who = failed.length === 1 ? (entries.find((entry) => entry.id === failed[0].entry)?.name ?? "1 item") : `${failed.length} items`;
    return `${who} stayed: ${explain({ status })}`;
  }

  /** Copies entries into a folder of another space, in the background. */
  async function copyTo(entries: Entry[], target: { space?: string; name: string; folder: string }) {
    let started = 0;
    const leftOut: string[] = [];
    await each(entries, ["keep_both", "skip"], async (entry, onClash) => {
      const secure = secureHere || !!spaces.data?.find((each) => each.id === target.space)?.secure; // suite 2 (#310)
      const copied = (await session.in(undefined, secure).call<Copied>("POST", "/copies", {
        from: { compartment: space?.space ?? "", entry: entry.id },
        to: { compartment: target.space ?? "", parent: parentID(target.folder) },
        on_clash: onClash,
      }))!;
      leftOut.push(...copied.left_out);
      if (!copied.skipped) started++;
    });
    if (!started) return;
    const what = entries.length === 1 ? entries[0].name : `${started} items`;
    notice({
      text: `Copying ${what} to ${target.name} in the background.${leftOut.length ? ` ${leftOut.length === 1 ? "1 file was" : `${leftOut.length} files were`} left out: not Stored yet.` : ""}`,
    });
  }

  const browsingFiles = (tab === "drive" || tab === "shared") && !atList;
  // Every "children" query holds a Listed, so the folder picker can share its cache.
  // A big folder shows its first page at once, the rest coming in behind (#216).
  const childrenKey = ["children", spaceKey, folder.id];
  const listed = {
    queryKey: childrenKey,
    // A refetch keeps showing the whole folder it had until the new one is complete.
    queryFn: () => here.listing(`/entries/${folder.id}/children`, (sofar) => {
      const had = client.getQueryData<Listed>(childrenKey);
      if (!had || had.partial) client.setQueryData(childrenKey, sofar);
    }),
    enabled: browsingFiles,
  };
  const listing = useQuery({ ...listed, select: (listed: Listed) => listed.entries });
  const partial = useQuery({ ...listed, select: (listed: Listed) => !!listed.partial }).data;
  const folderSize = useQuery({ ...listed, select: (listed: Listed) => listed.size }).data;
  const selecting = selected !== null && browsingFiles;
  const chosen = (listing.data ?? []).filter((entry) => selected?.has(entry.id));
  const allChosen = !partial && !!listing.data?.length && chosen.length === listing.data.length;

  return (
    <>
      <Header
        locked={false}
        lead={
          selecting ? (
            <button className="band-action band-lead" disabled={!listing.data?.length || partial} onClick={() => setSelected(new Set(allChosen ? [] : listing.data!.map((entry) => entry.id)))}>
              {allChosen ? "Deselect All" : "Select All"}
            </button>
          ) : undefined
        }
        actions={
          browsingFiles && (
            <button className="band-action" onClick={() => setSelected(selecting ? null : new Set())}>
              {selecting ? "Done" : "Select"}
            </button>
          )
        }
      >
        {selecting && (
          <p className="crumbs" role="status">
            <span className="number">{chosen.length}</span>&nbsp;selected
          </p>
        )}
        {!selecting && (tab === "drive" || tab === "shared") && (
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
        {atList && tab === "shared" && <SharedList session={session} onOpen={openCompartment} />}
        {browsingFiles && (
          <Listing
            title={folder.name}
            query={listing}
            size={folderSize}
            partial={partial}
            empty={space ? "Nothing here yet. Upload files or make a folder with the + button; every Guest sees what you add." : "Nothing here yet. Upload files or make a folder with the + button."}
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
                session={here}
                actions={
                  selecting ? undefined : (
                    <EntryActions
                      session={here}
                      entry={entry}
                      inCompartment={!!space}
                      each={each}
                      ops={ops}
                      onMove={() => setMoving([entry])}
                      onCopy={() => setCopying([entry])}
                      onDelete={() => remove([entry])}
                    />
                  )
                }
              />
            )}
          />
        )}
        {tab === "trash" && <Trash session={session} />}
        {tab === "more" && <More session={session} onLocked={onLocked} onLoggedOut={onLoggedOut} kept={kept} onClearKept={() => setKept([])} />}
      </main>

      {browsingFiles && !selecting && (
        <button className="fab" aria-label="Upload or make a folder" onClick={() => setAdding(true)}>
          <Icon name="plus" />
        </button>
      )}
      {atList && tab === "shared" && owner && (
        <button className="fab" aria-label="New Compartment" onClick={() => setMaking(true)}>
          <Icon name="plus" />
        </button>
      )}
      <input
        ref={picker}
        type="file"
        accept="*/*" // any type, so iOS hands over originals instead of converting HEIC and compressing video
        multiple
        hidden
        onChange={(event) => (setPreparing(false), event.target.files?.length && setPending([...event.target.files]), (event.target.value = ""))}
      />
      <input
        ref={folderPicker}
        type="file"
        multiple
        hidden
        onChange={(event) => {
          setPreparing(false);
          const files = [...(event.target.files ?? [])].filter((file) => !clutter(file.name));
          if (files.length) setPending(files);
          event.target.value = "";
        }}
      />

      {full && !upload && (
        <section className="upload full" role="status">
          Waiting for room: the Gateway is Storing what it has. This carries on by itself.
        </section>
      )}
      {preparing && !upload && (
        <section className="upload" role="status">
          <span>Preparing your files…</span>
          <span className="sweep" />
        </section>
      )}
      {trashing > 0 && !upload && !downloading && (
        <section className="upload" role="status">
          <span>Moving {trashing === 1 ? "1 item" : `${trashing} items`} to Trash…</span>
          <span className="sweep" />
        </section>
      )}
      {gathering && !upload && (
        <section className="upload" role="status">
          <span>Finding everything in the folders…</span>
          <span className="sweep" />
        </section>
      )}
      {downloading && !upload && (
        <section className="upload" aria-label="Download progress">
          <span>
            Downloading <b>{downloading.name}</b>
            {downloading.total - downloading.done > 1 && <span className="quiet"> and {downloading.total - downloading.done - 1} more</span>}
          </span>
          <span className="number">
            {downloading.done + 1} of {downloading.total}
            {downloading.part && ` · ${downloading.part}`}
          </span>
          <progress max={downloading.total} value={downloading.done} aria-label="Files downloaded" />
        </section>
      )}
      {stopping && upload?.files && (
        <Confirm
          title="Stop uploading?"
          body={`${upload.done!.toLocaleString()} of ${upload.files.toLocaleString()} files are done and stay. The rest aren't uploaded; pick the same files again to carry on.`}
          action="Stop uploading"
          dismiss="Keep uploading"
          danger
          onConfirm={() => stopper.current?.abort()}
          onClose={() => setStopping(false)}
        />
      )}
      {upload && (
        <section className="upload" aria-label="Upload progress">
          {upload.files ? (
            <>
              <span>
                Uploading{" "}
                <b>
                  {upload.done!.toLocaleString()} of {upload.files.toLocaleString()} files
                </b>
              </span>
              <span className="number">{full ? "Waiting for room" : `${formatSize(upload.sent)} of ${formatSize(upload.size)}`}</span>
              <progress max={upload.size || 1} value={upload.sent} aria-label="Batch uploaded" />
            </>
          ) : (
            <>
              <span>
                Uploading <b>{upload.name}</b>
              </span>
              <span className="number">{full ? "Waiting for room" : `${upload.size ? Math.floor((upload.sent / upload.size) * 100) : 100}%`}</span>
              <progress max={upload.size || 1} value={upload.sent} aria-label={`${upload.name} uploaded`} />
            </>
          )}
          {stopper.current && (
            <button className="link stop" onClick={() => (upload.files ? setStopping(true) : stopper.current?.abort())}>
              Cancel
            </button>
          )}
        </section>
      )}

      {selecting ? (
        <nav className="tabs" aria-label="Selection">
          <button className="tab" disabled={!chosen.length} onClick={() => setMoving(chosen)}>
            Move
          </button>
          {owner && (
            <button className="tab" disabled={!chosen.length} onClick={() => setCopying(chosen)}>
              Copy
            </button>
          )}
          <button className="tab" disabled={!chosen.length || !!downloading} onClick={() => downloadAll(chosen, folder.name)}>
            Download
          </button>
          <button className="tab danger" disabled={!chosen.length} onClick={() => (remove(chosen), setSelected(new Set()))}>
            <Icon name="trash" />
            Delete
          </button>
        </nav>
      ) : (
        <nav className="tabs" aria-label="Main">
          {(owner
            ? ([
                ["drive", "folder", "Drive"],
                ["shared", "compartment", "Shared"],
                ["trash", "trash", "Trash"],
                ["more", "more", "More"],
              ] as const)
            : ([
                ["shared", "compartment", "Files"],
                ["trash", "trash", "Trash"],
                ["more", "more", "More"],
              ] as const)
          ).map(([name, icon, label]) => (
            <button key={name} className="tab" aria-current={tab === name ? "page" : undefined} onClick={() => switchTab(name)}>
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
          onUpload={() => (setAdding(false), setPreparing(true), picker.current!.click())}
          onCamera={() => (setAdding(false), setCamera(true))}
          onUploadFolder={"webkitdirectory" in HTMLInputElement.prototype ? () => (setAdding(false), setPreparing(true), folderPicker.current!.click()) : undefined}
          onFolder={(name) =>
            each([{ name }], ["keep_both", "skip"], (item, onClash) => here.call("POST", `/entries/${folder.id}/folders`, { name: item.name, on_clash: onClash }))
          }
        />
      )}
      {moving && (
        <FolderPicker
          session={here}
          spaceKey={spaceKey}
          root={space?.name ?? "Drive"}
          title={`Move ${moving.length === 1 ? "1 item" : `${moving.length} items`} to…`}
          action="Move here"
          onClose={() => setMoving(null)}
          onPick={(target) => {
            const entries = moving;
            setMoving(null);
            setSelected(null);
            each(entries, ["keep_both", "skip"], (entry, onClash) => here.call("POST", `/entries/${entry.id}/move`, { parent: parentID(target), on_clash: onClash }));
          }}
        />
      )}
      {copying && (
        <CopyPicker
          session={session}
          from={space?.space}
          count={copying.length}
          onClose={() => setCopying(null)}
          onPick={(target) => {
            const entries = copying;
            setCopying(null);
            setSelected(null);
            copyTo(entries, target);
          }}
        />
      )}
      {making && <NewCompartment session={session} onClose={() => setMaking(false)} />}
      {clash && <ClashPrompt question={clash} />}
      {password && <PasswordSheet question={password} />}
      {seeingKept && (
        <Sheet title="This session's File Passwords" onClose={() => setSeeingKept(false)}>
          <KeptPasswords kept={kept} onClear={() => (setKept([]), setSeeingKept(false))} />
        </Sheet>
      )}
      {playing && (
        <Player
          name={playing.name}
          type={playing.type}
          source={playing.source}
          thumbnail={playing.media[playing.at] && client.getQueryData<string>(["thumbnail", playing.media[playing.at].id, playing.media[playing.at].version])}
          image={nearPhoto(playing.media[playing.at])}
          at={playing.at}
          count={playing.media.length}
          onStep={async (by) => {
            const entry = playing.media[playing.at + by];
            try {
              const source = entry && (await readable({ entry: entry.id, version: entry.version!, size: entry.size }, entry.protected, entry.name));
              if (!source) return false;
              setPlaying({ ...playing, name: entry.name, type: mediaType(entry.name)!, source, at: playing.at + by });
              return true;
            } catch (err) {
              notice({ text: `${entry.name}: ${explain(err)}` });
              return false;
            }
          }}
          onClose={() => setPlaying(null)}
          onDownload={() => {
            // The notice sits above the player, so it stays open (#294).
            notice({ text: `Downloading ${playing.name}…` });
            download(playing.source, playing.name).catch((err) => notice({ text: `${playing.name}: ${explain(err)}` }));
          }}
        />
      )}
      {camera && <Camera onDone={(files) => (setCamera(false), setPending(files))} onClose={() => setCamera(false)} />}
      {pending && (
        <UploadSheet
          names={(fresh ?? pending).map((file) => file.name)}
          already={fresh && pending.length - fresh.length}
          where={folder.name}
          required={uploadsAsk.data !== "optional"} // asked for until the setting says otherwise
          onCancel={() => setPending(null)}
          onUpload={(given, copied) => {
            const files = fresh ?? pending;
            setPending(null);
            if (given && copied) keep(files.map((file) => file.name), given, copied);
            uploadFiles(files, given ?? undefined);
          }}
        />
      )}
    </>
  );
}

function Listing({
  title,
  query,
  size,
  partial,
  empty,
  row,
}: {
  title: string;
  query: UseQueryResult<Entry[]>;
  size?: number;
  partial?: boolean; // more pages on their way
  empty: string;
  row: (entry: Entry) => React.ReactNode;
}) {
  const building = useBuilding(query.isPending, query.refetch);
  const shown = useRowWindow(query.data?.length ?? 0);
  return (
    <>
      <h1 className="section">
        {title}
        {query.data && (
          <span className="number">
            {partial ? "Loading…" : query.data.length === 1 ? "1 item" : `${query.data.length.toLocaleString()} items`}
            {!!size && ` · ${formatSize(size)}`}
          </span>
        )}
      </h1>
      {building && <BuildingIndex building={building} />}
      {query.isPending && !building && (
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
      {!!query.data?.length && (
        <ul className="rows" ref={shown.list} style={{ paddingTop: shown.above, paddingBottom: shown.below }} aria-busy={partial}>
          {query.data.slice(shown.start, shown.end).map(row)}
        </ul>
      )}
    </>
  );
}

/**
 * While a listing waits on the Gateway rebuilding its Index after Unlock,
 * how far it has got, polled each second (the Owner's only: a Guest's
 * status has no index). It polls for as long as the listing waits: just
 * after Unlock the Index is "not loaded" until Storage connects, and only
 * then "rebuilding". Once it is done the listing asks again at once,
 * rather than at its next retry.
 */
function useBuilding(waiting: boolean, refetch: () => unknown): Building | undefined {
  const gateway = useQuery({
    queryKey: ["status"],
    queryFn: status,
    enabled: waiting,
    refetchInterval: 1000, // only while enabled: the listing is waiting
  });
  const building = waiting && gateway.data?.index === "rebuilding" ? (gateway.data.building ?? { step: "snapshot", done: 0, total: 0 }) : undefined;
  const was = useRef(false);
  useEffect(() => {
    if (was.current && !building && waiting) refetch();
    was.current = !!building;
  }, [building, waiting, refetch]);
  return building;
}

const BUILDING_STEPS: [Building["step"], string][] = [
  ["snapshot", "Reading the Snapshot"],
  ["journal", "Replaying the Journal"],
];

/** Shown first, and only while it happens: the one Unlock that moves the Journal (#360). */
const MOVING_STEP: [Building["step"], string] = ["moving", "Moving the Journal"];

/** The Index rebuilding, in the listing's place (#315): its steps, and a bar that counts the Journal's records, or the objects a move has copied. */
function BuildingIndex({ building }: { building: Building }) {
  const moving = building.step === "moving";
  const steps = moving ? [MOVING_STEP, ...BUILDING_STEPS] : BUILDING_STEPS;
  const at = steps.findIndex(([step]) => step === building.step);
  const counted = (building.step === "journal" || moving) && building.total > 0;
  return (
    <section className="building" role="status" aria-label="Building the index">
      <p className="building-title">Building the index</p>
      <p className="quiet">After each Unlock the Gateway rebuilds it from the Storage Backend. Your files appear here when it's done.</p>
      {counted ? <progress max={building.total} value={building.done} aria-label={moving ? "Journal objects copied" : "Journal records replayed"} /> : <div className="sweep" aria-hidden="true" />}
      <ol className="building-steps">
        {steps.map(([step, label], i) => (
          <li key={step} className={i < at ? "done" : i === at ? "current" : undefined} aria-current={i === at ? "step" : undefined}>
            <span className="step-mark">{i < at && <Icon name="check" size={16} />}</span>
            {label}
            {i === at && counted && (
              <span className="number">
                {building.done.toLocaleString()} of {building.total.toLocaleString()} {moving ? "copied" : "records"}
              </span>
            )}
          </li>
        ))}
      </ol>
    </section>
  );
}

// facts is an Entry's metadata line, as its row and its ⋯ sheet print it.
function facts(entry: Entry): string {
  const meta = entry.folder
    ? ["Folder", entry.size > 0 && formatSize(entry.size), entry.mirror && "Mirrored", entry.one_copy && "One copy"]
    : [
        entry.protected && "File Password", // first, so a narrow row cuts the date rather than this
        formatSize(entry.protected ? plaintextSize(entry.size) : entry.size),
        formatDate(entry.trashed ?? entry.modified),
        entry.name.includes("(Conflict Copy") && "Conflict Copy",
      ];
  return meta.filter(Boolean).join(" · ");
}

function Row({ entry, session, selected, onOpen, actions }: { entry: Entry; session: Session; selected?: boolean; onOpen: () => void; actions?: React.ReactNode }) {
  return (
    <li className="row" aria-selected={selected}>
      <button className="row-main" onClick={onOpen} aria-pressed={selected}>
        {selected !== undefined && <span className="tick">{selected && <Icon name="check" size={18} />}</span>}
        {entry.thumbnail || fillable(session, entry) ? <Thumbnail session={session} entry={entry} /> : <Icon name={entry.folder ? "folder" : "file"} />}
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
        {!entry.folder && <Seal state={entry.state} />}
      </button>
      {actions}
    </li>
  );
}

const thumbnails = queue(THUMBNAILS_AT_ONCE);
let keptThumbnails: ReturnType<typeof keeper> | undefined;

// Photos and videos Stored without a thumbnail get one from the Owner's
// browser when their row comes near (#339): it reads the file, a video only
// up to a frame, and sends the thumbnail to the Gateway.
const making = queue(2);
const MAKE_FRAME_WAIT_MS = 20_000; // the video's first ranges may come from Telegram
const MAKE_IMAGE_MAX = 64 << 20; // larger photos are left with the icon
const made = new Set<string>(); // Versions given one this session: fetched like any other now
const unmakeable = new Set<string>(); // Versions the browser couldn't draw: not tried again this session

/** Whether this browser should make the row's missing thumbnail. */
function fillable(session: Session, entry: Entry): boolean {
  const type = mediaType(entry.name);
  return (
    session.role === "owner" &&
    !entry.folder &&
    !entry.protected &&
    !entry.trashed &&
    entry.state === "stored" &&
    !!entry.version &&
    !unmakeable.has(entry.version) &&
    !!type &&
    (type.startsWith("video") || (type.startsWith("image") && entry.size <= MAKE_IMAGE_MAX))
  );
}

/** Makes entry's thumbnail, sends it to the Gateway and returns it as a JPEG. */
async function makeMissing(session: Session, entry: Entry): Promise<Uint8Array<ArrayBuffer>> {
  const version = entry.version!;
  const type = mediaType(entry.name)!;
  const source = plaintext(session, { entry: entry.id, version, size: entry.size });
  let jpeg: string | undefined;
  try {
    if (type.startsWith("video")) {
      const playing = await play(source, type);
      try {
        jpeg = await videoThumbnail(playing.url, MAKE_FRAME_WAIT_MS);
      } finally {
        playing.stop();
      }
    } else {
      jpeg = await makeThumbnail(new Blob([await source.slice(0, source.size).arrayBuffer()], { type }));
    }
  } catch {
    // unreadable now: left as it is
  }
  if (!jpeg) {
    unmakeable.add(version);
    throw new Error("No thumbnail");
  }
  await session.addThumbnail(entry.id, version, jpeg);
  made.add(version);
  return Uint8Array.from(atob(jpeg), (c) => c.charCodeAt(0));
}

/**
 * A row's thumbnail; the file icon until it loads, or if it can't. It is
 * fetched once the row is within about a screen of view (#216).
 */
function Thumbnail({ session, entry }: { session: Session; entry: Entry }) {
  const client = useQueryClient();
  const spot = useRef<HTMLSpanElement>(null);
  const near = useRef(false);
  const [wanted, setWanted] = useState(false);
  useEffect(() => {
    const watcher = new IntersectionObserver(([seen]) => ((near.current = seen.isIntersecting), seen.isIntersecting && setWanted(true)), { rootMargin: "100% 0px" });
    watcher.observe(spot.current!);
    return () => watcher.disconnect();
  }, []);
  const key = ["thumbnail", entry.id, entry.version] as const;
  const thumbnail = useQuery({
    queryKey: key,
    queryFn: async () => {
      try {
        const missing = !entry.thumbnail && !made.has(entry.version!);
        const jpeg = missing ? await making(() => makeMissing(session, entry), () => near.current) : await thumbnails(() => session.thumbnail(entry.id, entry.version!), () => near.current);
        return thumbnailURL(jpeg);
      } catch (err) {
        if (err instanceof Skipped) setWanted(false); // scrolled away before its turn: fetched when it comes near again
        throw err;
      }
    },
    enabled: wanted,
    staleTime: Infinity,
    retry: false,
  });
  useEffect(() => {
    if (!thumbnail.data) return;
    keptThumbnails ??= keeper(THUMBNAILS_KEPT, (old) => client.removeQueries({ queryKey: old, exact: true }));
    keptThumbnails.keep(key, thumbnail.data);
  }, [thumbnail.data]); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <span ref={spot} className="thumb-spot">
      {thumbnail.data ? <img className="thumb" src={thumbnail.data} alt="" width={40} height={40} /> : <Icon name="file" />}
    </span>
  );
}

type Each = <T extends { name: string }>(items: T[], choices: OnClash[], run: (item: T, onClash: OnClash) => Promise<unknown>) => Promise<void>;

/** Why a Guest can't change an Entry, or "" if they can. */
function barred(session: Session, entry: Entry): string {
  if (session.role === "owner" || sameEmail(entry.added_by, session.identity)) return "";
  return entry.added_by ? `Only ${entry.added_by} or the Owner can change this.` : "Only the Owner can change this.";
}

function EntryActions(props: {
  session: Session;
  entry: Entry;
  inCompartment: boolean;
  each: Each;
  ops: FileOps;
  onMove: () => void;
  onCopy: () => void;
  onDelete: () => void;
}) {
  const { session, entry, inCompartment, each, ops, onMove, onCopy, onDelete } = props;
  const [sheet, setSheet] = useState<"menu" | "rename" | "versions" | "where" | null>(null);
  const reason = barred(session, entry);
  // An action only whoever added the Entry, or the Owner, may take.
  const action = (icon: IconName, label: string, run: () => void, danger?: boolean) => (
    <button key={label} className={danger ? "sheet-item danger" : "sheet-item"} onClick={run}>
      <Icon name={icon} size={20} />
      {label}
    </button>
  );
  const theirs = (icon: IconName, label: string, run: () => void, danger?: boolean) =>
    reason ? <Barred key={label} icon={icon} label={label} reason={reason} danger={danger} /> : action(icon, label, run, danger);
  const client = useQueryClient();
  const notice = useNotice();
  const close = () => setSheet(null);

  const owner = session.role === "owner";
  const protection = useProtection(session, session.space, entry.folder && owner);
  // Settings flip at once, the sheet staying open; a refusal flips them back (#433).
  const mirror = useFlip(!!entry.mirror, (on) => session.call(on ? "PUT" : "DELETE", `/entries/${entry.id}/mirror`));
  const oneCopy = useFlip(!!entry.one_copy, (on) => session.call("PUT", `/entries/${entry.id}/one-copy`, { one_copy: on }));
  const showMirror = entry.folder && !inCompartment;
  const showOneCopy = entry.folder && owner && !!protection.data && protection.data.offered.length > 0;
  const stored = useQuery({
    queryKey: ["stored", session.space, entry.id, entry.version],
    queryFn: async () => (await session.call<{ held: Record<string, Holding> }>("POST", `/entries/${entry.id}/stored`))!.held,
    enabled: sheet === "menu",
  });
  const accounts = useQuery({ queryKey: ["status"], queryFn: status, enabled: (sheet === "menu" || sheet === "where") && owner }); // for the accounts' names (#457)
  const accountNames = namesOf(accounts.data?.accounts);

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
              (close(), entry.folder ? ops.downloadAll([entry], entry.name) : ops.open({ entry: entry.id, version: entry.version!, size: entry.size }, entry.protected, entry.name, true)),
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
            {!stored.isError && (
              <div className="sheet-item setting" role="group" aria-label="Stored on">
                <Icon name="accounts" size={20} />
                <span className="sheet-text">
                  Stored on
                  {(stored.data ? storedOn(stored.data, !entry.folder, formatSize, accountNames) : ["Looking…"]).map((line) => (
                    <span key={line} className="sheet-reason">
                      {line}
                    </span>
                  ))}
                </span>
              </div>
            )}
            {(showMirror || showOneCopy) && <div className="sheet-group">Settings</div>}
            {showMirror && (
              <SwitchItem icon="mirror" label="Mirror" on={mirror.on} onFlip={mirror.flip}>
                {mirror.on ? "Copied to the Mirror, so losing a Storage Account doesn't lose it." : "Not copied to the Mirror."}
              </SwitchItem>
            )}
            {showOneCopy && (
              <SwitchItem icon="file" label="Single copy of new files" on={oneCopy.on} onFlip={oneCopy.flip}>
                {oneCopy.on ? "Stored once, to save space. Losing that account loses them." : `Coded ${schemeName(protection.data!.scheme)}, like the rest of the drive.`}
              </SwitchItem>
            )}
            {showOneCopy && oneCopy.on && (
              <button className="sheet-item setting" onClick={() => setSheet("where")}>
                <Icon name="accounts" size={20} />
                <span className="sheet-text">
                  Goes to
                  <span className="sheet-reason">{oneCopyWhere(entry.one_copy_where, accountNames)}</span>
                </span>
                <Icon name="chevron" size={20} />
              </button>
            )}
            {theirs("trash", "Move to Trash", () => (close(), onDelete()), true)}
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
      {sheet === "where" && <WhereSheet session={session} entry={entry} accounts={(accounts.data?.accounts ?? []).filter((account) => account.id !== "" && !account.removed && !account.draining)} onClose={close} />}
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

/** Upload, Camera and Folder. A File Password is chosen afterwards, on the last step of an upload. */
function AddSheet({
  title,
  onClose,
  onUpload,
  onCamera,
  onUploadFolder,
  onFolder,
}: {
  title: string;
  onClose: () => void;
  onUpload: () => void;
  onCamera: () => void;
  onUploadFolder?: () => void; // where the browser can pick a folder
  onFolder: (name: string) => void;
}) {
  const [naming, setNaming] = useState(false);
  return (
    <Sheet title={title} onClose={onClose}>
      {naming ? (
        <NameForm label="Folder name" initial="" action="Make folder" onSubmit={(name) => (onClose(), onFolder(name))} onCancel={onClose} />
      ) : (
        <>
          <div className="add-actions">
            <button className="add-action" onClick={onUpload}>
              <Icon name="upload" size={28} />
              Upload
            </button>
            {onUploadFolder && (
              <button className="add-action" onClick={onUploadFolder}>
                <Icon name="uploadFolder" size={28} />
                Upload folder
              </button>
            )}
            <button className="add-action" onClick={onCamera}>
              <Icon name="camera" size={28} />
              Camera
            </button>
            <button className="add-action" onClick={() => setNaming(true)}>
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
              {i > 0 && session.role === "owner" && (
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
      <p className="quiet">Versions are kept for 30 days.{session.role !== "owner" && " Only the Owner can restore an earlier one."}</p>
    </Sheet>
  );
}

/** Picks a folder of one space: Move's and Copy's destination. onUp leaves the space's root. */
function FolderPicker(props: {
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
  const folders = useQuery({ queryKey: ["children", spaceKey, here.id], queryFn: () => session.listing(`/entries/${here.id}/children`), select: (listed: Listed) => listed.entries });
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
function CopyPicker(props: {
  session: Session;
  from?: string; // the Compartment copied from; none for the drive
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

/** Every space's Trash on one page: the drive's first (the Owner's only), then each Compartment's that holds anything. */
function Trash({ session }: { session: Session }) {
  const compartments = useCompartments(session);
  const spaces = [
    ...(session.role === "owner" ? [{ key: "drive", name: "Drive", session: session.in() }] : []),
    ...(compartments.data ?? []).map((compartment) => ({ key: compartment.id, name: compartment.name, session: session.in(compartment.id) })),
  ];
  const trashes = useQueries({ queries: spaces.map((space) => ({ queryKey: ["trash", space.key], queryFn: () => space.session.list("/trash") })) });
  const loading = compartments.isPending || trashes.some((trash) => trash.isPending);
  const shown = spaces.map((space, i) => ({ space, trash: trashes[i] })).filter(({ trash }) => trash.isError || !!trash.data?.length);

  if (!shown.length)
    return (
      <>
        <h1 className="section">Trash</h1>
        {loading ? (
          <ul className="rows" aria-busy="true" aria-label="Loading">
            {[0, 1].map((i) => (
              <li key={i} className="row skeleton" />
            ))}
          </ul>
        ) : (
          <p className="quiet empty">Trash is empty. Deleted files wait here for 30 days before they are gone for good.</p>
        )}
      </>
    );
  return (
    <>
      {shown.map(({ space, trash }) => (
        <TrashSection key={space.key} session={space.session} name={space.name} trash={trash} />
      ))}
      <p className="quiet">
        {session.role === "owner" ? "Tap an item to restore it." : "Tap something you added to restore it. Only the Owner can delete permanently."} Items are kept for 30 days.
      </p>
    </>
  );
}

/** One space's Trash, with its own Empty Trash for the Owner. */
function TrashSection({ session, name, trash }: { session: Session; name: string; trash: UseQueryResult<Entry[]> }) {
  const client = useQueryClient();
  const notice = useNotice();
  const [confirm, setConfirm] = useState<{ title: string; body: string; action: string; working: string; run: () => Promise<unknown> } | null>(null);
  const owner = session.role === "owner";
  const act = (run: () => Promise<unknown>) => run().catch((err) => notice({ text: explain(err) })).finally(() => client.invalidateQueries());

  return (
    <>
      <Listing
        title={name}
        query={trash}
        empty=""
        row={(entry) => (
          <Row
            session={session}
            key={entry.id}
            entry={entry}
            onOpen={() => (notice({ text: `Restoring ${entry.name}…` }), act(() => session.call("POST", `/entries/${entry.id}/restore`).then(() => notice({ text: `${entry.name} restored` }))))}
            actions={
              owner && (
                <button
                  className="row-more"
                  aria-label={`Delete ${entry.name} permanently`}
                  onClick={() =>
                    setConfirm({
                      title: `Delete ${entry.name} permanently?`,
                      body: "It can't be restored afterwards, not even with the Recovery Phrase.",
                      action: "Delete permanently",
                      working: "Deleting…",
                      run: () => session.call("POST", `/entries/${entry.id}/purge`).then(() => notice({ text: `${entry.name} deleted permanently` })),
                    })
                  }
                >
                  <Icon name="trash" />
                </button>
              )
            }
          />
        )}
      />
      {owner && !!trash.data?.length && (
        <button
          className="button danger wide trash-empty"
          onClick={() =>
            setConfirm({
              title: `Empty ${name}'s Trash?`,
              body: `${trash.data!.length === 1 ? "1 item" : `${trash.data!.length} items`} will be deleted permanently. They can't be restored afterwards.`,
              action: "Empty Trash",
              working: "Emptying…",
              run: () => {
                const count = trash.data!.length;
                return session.call("DELETE", "/trash").then(() => notice({ text: `${name}'s Trash emptied: ${count === 1 ? "1 item" : `${count} items`} deleted` }));
              },
            })
          }
        >
          Empty {name}'s Trash
        </button>
      )}
      {confirm && <Confirm {...confirm} danger onConfirm={() => act(confirm.run)} onClose={() => setConfirm(null)} />}
    </>
  );
}

/** A setting's state, flipped at once on a tap and back again if the Gateway refuses (#433). */
function useFlip(saved: boolean, send: (on: boolean) => Promise<unknown>) {
  const client = useQueryClient();
  const notice = useNotice();
  const [wanted, setWanted] = useState<boolean | null>(null); // until the saved state catches up
  useEffect(() => {
    if (wanted === saved) setWanted(null);
  }, [saved, wanted]);
  const on = wanted ?? saved;
  const flip = () => {
    setWanted(!on);
    send(!on).then(
      () => client.invalidateQueries(),
      (err) => (setWanted(null), notice({ text: explain(err) })),
    );
  };
  return { on, flip };
}

/** A setting in a sheet: what it is, what it does now, and an On/Off switch. */
function SwitchItem({ icon, label, on, onFlip, children }: { icon: IconName; label: string; on: boolean; onFlip: () => void; children: ReactNode }) {
  return (
    <button className="sheet-item setting" role="switch" aria-checked={on} onClick={onFlip}>
      <Icon name={icon} size={20} />
      <span className="sheet-text">
        {label}
        <span className="sheet-reason">{children}</span>
      </span>
      <span className="switch" aria-hidden="true" />
    </button>
  );
}

/** Where a folder's One copy files go, in words (#482). */
function oneCopyWhere(where: string | undefined, names: (id: string) => string): string {
  if (where === "spread") return "Spread evenly over the accounts";
  if (where?.startsWith("account:")) return `${names(where.slice("account:".length))}, while it has room`;
  return "The account with the most room";
}

/** Chooses where a folder's One copy files go (#482). */
function WhereSheet({ session, entry, accounts, onClose }: { session: Session; entry: Entry; accounts: Account[]; onClose: () => void }) {
  const client = useQueryClient();
  const notice = useNotice();
  const [busy, setBusy] = useState(false);
  const current = entry.one_copy_where ?? "";
  const choose = (where: string) => {
    if (where === current) return onClose();
    setBusy(true);
    session
      .call("PUT", `/entries/${entry.id}/one-copy-where`, { where })
      .then(
        () => {
          client.invalidateQueries(); // the listing, wherever it is
          onClose();
        },
        (err) => (setBusy(false), notice({ text: explain(err) })),
      );
  };
  const choices: { where: string; label: string; reason: string }[] = [
    { where: "", label: "The most room", reason: "Each file goes to the account with the most room left." },
    { where: "spread", label: "Spread evenly", reason: "Each file goes to the account holding the least." },
    ...accounts.map((account) => ({ where: `account:${account.id}`, label: accountLabel(account), reason: "While it has room; then the one with the most room." })),
  ];
  return (
    <Sheet title={`Where ${entry.name}'s files go`} onClose={onClose}>
      <p className="sheet-body quiet">For new files kept as a single copy. Files already stored stay where they are.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Where One copy files go">
        {choices.map((choice) => (
          <button key={choice.where} className="sheet-item" role="radio" aria-checked={choice.where === current} disabled={busy} onClick={() => choose(choice.where)}>
            <span className="sheet-text">
              {choice.label}
              <span className="sheet-reason">{choice.reason}</span>
            </span>
            {choice.where === current && <Icon name="check" size={20} />}
          </button>
        ))}
      </div>
    </Sheet>
  );
}
