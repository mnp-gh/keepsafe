// The Gateway's HTTP API as the browser uses it (ADR-0006, ADR-0008): plain
// calls while Locked, and once Unlocked a session whose every body is sealed.
import { ObsignetCrypto, type Source } from "./crypto/obsignet";
import type { PasskeyRecord } from "./passkey";

/** A Gateway answer that isn't a success. */
export class GatewayError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly retryAfter = 0, // seconds, from Retry-After
  ) {
    super(message);
  }

  get locked() {
    return this.status === 423;
  }
  /** 507: Staging is full and the Gateway is catching up. */
  get full() {
    return this.status === 507;
  }
  /** 409 on a name clash, rather than a change that doesn't fit the drive. */
  get clash() {
    return this.status === 409 && this.message.includes("already has that name");
  }
}

/** How long to wait before trying again when Staging is full (507 carries no Retry-After), in seconds (#317). */
export const ROOM_WAIT = 30;

export const sleep = (seconds: number, signal?: AbortSignal) =>
  new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, seconds * 1000);
    signal?.addEventListener("abort", () => (clearTimeout(timer), resolve()), { once: true });
  });

/**
 * Room for bytes in flight, shared by a batch's uploads (#327): take waits
 * until weight fits, though anything goes when nothing else is in flight;
 * give hands it back.
 */
export function byteBudget(bytes: number) {
  let used = 0;
  let waiting: (() => void)[] = [];
  return {
    async take(weight: number) {
      while (used > 0 && used + weight > bytes) await new Promise<void>((resolve) => waiting.push(resolve));
      used += weight;
    },
    give(weight: number) {
      used -= weight;
      const woken = waiting;
      waiting = [];
      woken.forEach((resolve) => resolve());
    },
  };
}

/** An upload the Owner cancelled (#325). */
export class Cancelled extends Error {
  constructor() {
    super("Cancelled");
  }
}

async function check(response: Response): Promise<Response> {
  if (response.ok) return response;
  throw new GatewayError(response.status, (await response.text()).trim(), Number(response.headers.get("Retry-After")) || 0);
}

async function bytes(path: string): Promise<Uint8Array<ArrayBuffer>> {
  return new Uint8Array(await (await check(await fetch(path))).arrayBuffer());
}

async function text(path: string): Promise<string> {
  return (await check(await fetch(path, { cache: "no-store" }))).text();
}

export interface Status {
  state: "locked" | "unlocked";
  /** How many Recovery Phrases Unlock takes: 2, or 1 on a drive not yet migrated (#246). */
  phrases: 1 | 2;
  /** The rest is the Owner's only (#202). */
  storage?: string;
  index?: string;
  /** "off", "connecting", "up to date", "N behind" or an error (ADR-0011). */
  mirror?: string;
  /** The Mirror goes to the archive account, not the bucket (#546). */
  mirror_archive?: boolean;
  /** What the Mirror keeps on the archive account (#546): files with a copy there, and every byte, Journals too; absent until a pass there has finished. */
  mirrored?: { files: number; bytes: number };
  archived?: { files: number; bytes: number };
  cold?: { files: number; bytes: number };
  cold_months?: number;
  /** What Staging holds, drive and Compartments together, while Unlocked (#342): cap is each one's. */
  staging?: {
    files: number;
    bytes: number;
    cap: number;
    /** Journal changes on the Gateway's disk, not yet on the accounts (#590): how many records, and for how long the oldest has waited. */
    saving?: { records: number; seconds: number };
    /** Why the Journal takes no more changes until the next Unlock (#590). */
    stopped?: "second_writer" | "set_aside";
  };
  /** Staged Versions that keep failing to Store, set aside so others go first (#199). */
  stuck?: number;
  /** The re-seal into format 2 after phrase B is added (#266): what is left, or "done". */
  reseal?: string;
  /** The secure Compartments (#250): "open", "closed", or absent until phrase C is made. */
  secure?: "open" | "closed";
  /** While index is "rebuilding": the step it is on, and the Journal records replayed of all (#315). */
  building?: Building;
  /** The Storage Accounts while Unlocked (#359): room is what the drive may still put there, in bytes. */
  accounts?: Account[];
  /** How much more can be stored coded 4+2 over the accounts, in bytes. */
  protected_room?: number;
  /** Versions, drive and Compartments, the repair pass last left less protected than their scheme (#362); absent until it has run. */
  less_protected?: number;
  counting?: boolean; // repair passes' figures still to come after Unlock (#461)
  /** What the files, drive and Compartments, take before coding, as the repair pass last counted; beside the accounts' `used`, which includes parity. */
  files_bytes?: number;
  /** The types of account that can be added from the browser: "drive" with a Google OAuth client (#431), "koofr" (#555), and "telegram" with its sidecar (#544). */
  add_types?: string[];
  /** What is still to move onto the Storage Accounts (#445); absent once everything is there. */
  moving?: Movement[];
}

/** One movement in Moving now (#574), for the drive ("") or a Compartment's ID: accounts by ID, "" for Telegram. */
export interface Movement {
  /** "onto", "drain", "accounts", "archive", "cold", "convert" (#626), or "journal" and "compartment" for what moves at the next Unlock; a Compartment's "journal" moves now (#608). */
  kind: string;
  space: string;
  from: string[] | null;
  /** Empty where the Journal Accounts take it. */
  to: string[] | null;
  /** Versions with a Chunk still to move, and the bytes the accounts moved off still hold of them. */
  files: number;
  bytes: number;
  /** For "convert", the bytes of every file it covers, converted or not. */
  of?: number;
  /** Moved within the last minute, or a Compartment's Journal being moved; speed in bytes a second over that minute (#605). */
  working?: boolean;
  speed?: number;
  /** A Journal's records and Snapshots copied so far, of all to copy; once all are, the copy is being checked (#657). */
  done?: number;
  total?: number;
  /** Its accounts inside a slow-down now. */
  waiting?: string[];
  /** Why the last repair pass moved none of it (#603), or a Compartment's Journal couldn't move (#608). */
  stuck?: string;
}

export interface Account {
  id: string;
  /** It keeps the drive's Journal (#554). */
  journal: boolean;
  /** Marked to keep the drive's Journal, and still to get its copy (#554). */
  journal_wanted?: boolean;
  /** An open Compartment's Journal is on it, so it can't be removed (#554). */
  compartment_journal?: boolean;
  room: number;
  /** "ok", "starting", "refused" while its login waits to be tried again (#598), or "error: …" */
  state: string;
  /** When an account whose login was refused is tried again, in ms (#598). */
  retry_at?: number;
  /** Its login was refused for too many tries (#598). */
  too_many?: boolean;
  /** Marked draining in config.json: it takes no new pieces, and the repair pass empties it (#363). */
  draining?: boolean;
  /** The drive's archive account (#546): it holds only archived copies, takes no new pieces, and the repair pass moves its ordinary ones off. */
  archive?: boolean;
  /** What it shows as, if the Owner renamed it (#457); its ID otherwise. */
  name?: string;
  /** The slow-downs it answered with since Unlock (#474): how many, the last wait asked for (0 if it didn't say), and when, in ms. */
  waits?: { count: number; last_seconds: number; at: number };
  /** How fast it transfers now, in bytes a second over the last minute; absent when idle (#615). */
  speed?: { down: number; up: number };
  /** Its last speed test since Unlock: running, its speeds, or why it failed (#615). */
  speed_test?: { running: boolean; down: number; up: number; error?: string };
  /** A draining account's bytes still on it, once a repair pass has counted. */
  left?: number;
  /** What Obsignet keeps there, drive and Compartments, in bytes, as the daily repair pass last counted (#439); absent until it has run. */
  used?: number;
  /** Removed for good from More (#363), though config.json still lists it. */
  removed?: boolean;
  /** The type it runs as, such as "drive", "koofr" or "telegram" (#555, #544); absent for today's Telegram. */
  type?: string;
  /** The login it signs in as: its Google account once Obsignet has asked (#452), its Koofr email (#555), or a Telegram account's @username or phone (#544). */
  email?: string;
  /** The most Obsignet uses of it, in bytes, set from More (#443); room is already cut to it. */
  limit?: number;
}

/** A step of rebuilding the Index; done of total counts only during "journal". */
export interface Building {
  /** "moving" only at the Unlock that moves the Journal to the Journal Accounts (#360). */
  step: "moving" | "snapshot" | "journal";
  done: number;
  total: number;
}

export const status = async (): Promise<Status> => JSON.parse(await text("/status"));

/** What the browser needs before its first sealed call, from plain endpoints. */
export interface Basics {
  crypto: ObsignetCrypto;
  identity: string; // the caller's Access email, bound when wrapping
  /** "none" is anyone but the Owner while Locked, or someone with no Compartments (ADR-0010). */
  role: "owner" | "guest" | "none";
  csrf: string;
}

export async function basics(): Promise<Basics> {
  const [crypto, who, csrf] = await Promise.all([
    bytes("/obsignet.wasm").then((wasm) => ObsignetCrypto.load(wasm)),
    text("/identity").then((body): { email: string; role: Basics["role"] } => JSON.parse(body)),
    text("/csrf-token"),
  ]);
  return { crypto, identity: who.email, role: who.role, csrf };
}

export const unlockKey = () => bytes("/unlock-key");
export const transportKey = () => bytes("/transport-key");

/** A Recovery Phrase as typed, in the form the Gateway reads: lowercase words, one space apart. */
const toBase64 = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes));
const fromBase64 = (text: string) => Uint8Array.from(atob(text), (char) => char.charCodeAt(0));

export const normalizePhrase = (phrase: string) => phrase.trim().toLowerCase().split(/\s+/).join(" ");

/** Unlocks with the Recovery Phrase, wrapped to the pinned Unlock Key. */
export async function unlock({ crypto, identity, csrf }: Basics, key: Uint8Array, phrase: string): Promise<void> {
  const wrapped = await crypto.wrapRecoveryPhrase(key, normalizePhrase(phrase), identity);
  await check(await fetch("/unlock", { method: "POST", headers: { "X-CSRF-Token": csrf }, body: wrapped }));
}

/** The passkey-sealed Recovery Phrase the Gateway keeps, or null if there is none (ADR-0013). */
export async function unlockPasskey(): Promise<PasskeyRecord | null> {
  const response = await fetch("/unlock-passkey", { cache: "no-store" });
  if (response.status === 404) return null;
  return (await check(response)).json();
}

// The Files API's shapes (internal/vault/entries.go, uploads.go).
interface EntryFields {
  id: string;
  name: string;
  state: "stored" | "staged";
  less_protected?: boolean;
  size: number; // a folder's: its files' newest Versions, the Trash left out
  versions_size?: number; // a folder's: every Version its files keep
  modified?: string;
  mirror: boolean;
  /** A folder whose new files keep one copy, its own choice or its folder's (#362). */
  one_copy?: boolean;
  /** Where its new files go first (#550, #573): to one_copy_accounts while they have room, Telegram's as "", or every account when absent; One copy files "order" to the highest in the account order, "spread" to the one holding the least. */
  one_copy_where?: OneCopyRule;
  one_copy_accounts?: string[];
  archive?: boolean;
  never_cold?: boolean;
  cold?: boolean;
  trashed?: string;
  protected: boolean; // the newest Version has a File Password
  thumbnail: boolean; // the newest Version has a thumbnail
  added_by?: string; // the Guest who may change it; absent for the Owner
}
/** An Entry that is a file: it always has a newest Version, Stored or staged. */
export interface FileEntry extends EntryFields {
  folder: false;
  version: string;
}
/** An Entry that is a folder: it has no Versions of its own. */
export interface FolderEntry extends EntryFields {
  folder: true;
  version?: undefined;
  thumbnail: false;
}
export type Entry = FileEntry | FolderEntry;
// Compartments (internal/vault/compartments.go, ADR-0010).
export interface Guest {
  email: string;
}
export interface Compartment {
  id: string;
  name: string;
  guests: Guest[];
  size: number;
  versions_size: number;
  stores?: StoreInfo[]; // the Owner's only
  /** Sealed under phrase C too (#250). */
  secure?: boolean;
  /** A secure Compartment while phrase C isn't typed, or in a list not sealed in suite 2 (#310): no name. */
  closed?: boolean;
  /** On the Storage Accounts (#361): its Journal Store is on both Journal Accounts. */
  on_accounts?: boolean;
  /** Mirrored whole (#546); the Owner's only. */
  mirrored?: boolean;
  /** Bytes each account holds of it, "" for Telegram, as the repair pass last counted; null before it has (#575). The Owner's only. */
  held?: Record<string, number> | null;
}
/** One of a Compartment's Stores as the Storage Backend names it. */
export interface StoreInfo {
  role: "content" | "journal";
  id: string;
  title: string;
  on?: string[]; // a Journal Store on the accounts: where, "" for Telegram (#424)
}
/** A bulk Delete or Restore's answer: the Entries it left alone, and why (#287). */
export interface LeftAlone {
  failed: { entry: string; error: "not_found" | "forbidden" | "refused" }[];
}

export interface Copied extends Placed {
  left_out: string[]; // files skipped for having nothing Stored yet
}
export interface Cursor {
  folder: boolean;
  name: string;
  id: string;
}
export interface Page {
  entries: Entry[];
  cursor: Cursor | null;
  size?: number; // the listed folder's Totals (ADR-0012); absent for the Trash
  versions_size?: number;
}
/** A whole listing: every page's Entries, and the listed folder's Totals. */
export interface Listed {
  entries: Entry[];
  partial?: boolean; // more pages are on their way (#216)
  size?: number;
  versions_size?: number;
}
export interface Version {
  id: string;
  size: number;
  added: string;
  state: "stored" | "staged";
  protected: boolean;
}
/** A name clash's resolution. Replace is for uploads only. */
export type OnClash = "" | "replace" | "keep_both" | "skip";
export interface Placed {
  entry: string;
  name: string;
  skipped?: boolean;
}
export interface Created {
  upload?: string;
  entry: string;
  skipped?: boolean;
  conflict?: boolean; // saved as a Conflict Copy
}
export interface NewUpload {
  parent: string;
  name: string;
  size: number;
  entry?: string; // a new Version of this file, based on base
  base?: string;
  on_clash: OnClash;
  protected?: boolean;
  thumbnail?: string; // a JPEG, base64
}

/** A protected file's header and the key its File Password gives. */
export interface Protection {
  header: Uint8Array;
  key: Uint8Array;
}

/**
 * A session: the Session Secret, held in this object's memory only, and
 * the ID the Gateway gave it. An ended session (401) is reopened once.
 */
export class Session {
  // The session ID, Session Secret and secure transport secret (#310), and
  // the open secure Compartments, shared with every space's view of the session.
  private readonly shared: { id: string; secret: Uint8Array; secureSecret: Uint8Array; secureIDs: Set<string>; handingOff?: Promise<void> };

  /**
   * prefix scopes the Files API to a space: "" for the drive, or a
   * Compartment's routes. A secure view seals every call with the secure
   * transport secret, in seal suite 2 (#310).
   */
  constructor(
    private readonly basics: Basics,
    private readonly transportKey: Uint8Array,
    private readonly prefix = "",
    from?: Session,
    private readonly secure = false,
  ) {
    this.shared = from?.shared ?? { id: "", secret: new Uint8Array(), secureSecret: new Uint8Array(), secureIDs: new Set() };
  }

  private get secret(): Uint8Array {
    return this.secure ? this.shared.secureSecret : this.shared.secret;
  }

  /**
   * The same session, its Files API calls going to a Compartment, or to the
   * drive with none; secure for a secure Compartment, or when asked, for a
   * call that carries one's content.
   */
  in(compartment?: string, secure = !!compartment && this.shared.secureIDs.has(compartment)): Session {
    return new Session(this.basics, this.transportKey, compartment ? `/compartments/${compartment}` : "", this, secure);
  }

  /** The space it calls: "drive", or the Compartment's ID, as settings are cached by. */
  get space(): string {
    return this.prefix.replace("/compartments/", "") || "drive";
  }

  /** Notes which Compartments are secure, so in() seals their calls in suite 2. */
  knowSecure(compartments: Compartment[]) {
    for (const each of compartments) if (each.secure && !each.closed) this.shared.secureIDs.add(each.id);
  }

  /** Runs the secure handoff (#310): this session's own secure transport secret, while the secure Compartments are open. */
  private secureHandoff(): Promise<void> {
    // Calls made at once share one handoff.
    this.shared.handingOff ??= (async () => {
      const { crypto, identity } = this.basics;
      const { sent, secret } = await crypto.newSecureHandoff(this.transportKey, identity);
      await this.in(undefined, false).send("POST", "/secure/keys", { handoff: toBase64(sent) });
      this.shared.secureSecret = secret;
    })().finally(() => (this.shared.handingOff = undefined));
    return this.shared.handingOff;
  }

  /** Forgets the secure transport secret, as the secure Compartments close. */
  forgetSecure() {
    this.shared.secureSecret.fill(0);
    this.shared.secureSecret = new Uint8Array();
  }

  get role(): Basics["role"] {
    return this.basics.role;
  }

  get identity(): string {
    return this.basics.identity;
  }

  private headers(extra: Record<string, string> = {}): Record<string, string> {
    const secure: Record<string, string> = this.secure ? { "X-Obsignet-Secure": "1" } : {};
    return { "X-CSRF-Token": this.basics.csrf, "X-Obsignet-Session": this.shared.id, ...secure, ...extra };
  }

  get crypto(): ObsignetCrypto {
    return this.basics.crypto;
  }

  async open(): Promise<void> {
    const { crypto, identity } = this.basics;
    const { wrapped, secret } = await crypto.newHandoff(this.transportKey, identity);
    this.shared.secret = secret;
    this.forgetSecure(); // a new session has no secure transport secret yet
    this.shared.id = await (await check(await fetch("/session", { method: "POST", headers: this.headers(), body: wrapped }))).text();
  }

  /** Makes phrase C (#250): the 48 words, C1 then C2, shown once. It takes effect at confirmKeyC. */
  async newKeyC(): Promise<string> {
    const { crypto, identity } = this.basics;
    const { handoff, keys } = await crypto.newPhraseCHandoff(this.transportKey, identity);
    try {
      const { phrase } = await this.call<{ phrase: string }>("POST", "/key-c", { handoff: toBase64(handoff) });
      return await crypto.openPhraseC(keys, identity, fromBase64(phrase));
    } finally {
      keys.fill(0);
    }
  }

  /** Opens the secure Compartments with phrase C as typed. */
  async openSecure(phrase: string): Promise<void> {
    const { crypto, identity } = this.basics;
    await this.send("POST", "/secure/open", { phrase: toBase64(await crypto.wrapPhraseC(this.transportKey, normalizePhrase(phrase), identity)) });
  }

  /** Logs out: ends this session; the Gateway stays Unlocked. */
  async end(): Promise<void> {
    await check(await fetch("/session", { method: "DELETE", headers: this.headers() }));
  }

  /** Locks the Gateway, ending every session. */
  async lock(): Promise<void> {
    await check(await fetch("/lock", { method: "POST", headers: this.headers() }));
  }

  /**
   * Sends a request, reopening the session once if the Gateway lost it. A
   * secure view runs the secure handoff first, and again if the Gateway
   * forgot it (428, after a Close).
   */
  private async retrying(request: () => Promise<Response>): Promise<Response> {
    if (this.secure && !this.shared.secureSecret.length) await this.secureHandoff();
    let response = await request();
    if (response.status === 401) {
      await this.open();
      if (this.secure) await this.secureHandoff();
      response = await request();
    } else if (response.status === 428 && this.secure) {
      await this.secureHandoff();
      response = await request();
    }
    return check(response);
  }

  /** A Files API call whose route answers with a body: the body sealed for this request, the answer opened. */
  async call<T>(method: string, route: string, body?: unknown): Promise<T> {
    const answer = await this.exchange(method, route, body);
    if (answer === null) throw new Error(`${method} ${route} answered with no body`);
    return answer as T;
  }

  /** A Files API call whose route answers with no body, such as a 204. */
  async send(method: string, route: string, body?: unknown): Promise<void> {
    await this.exchange(method, route, body);
  }

  private async exchange(method: string, route: string, body?: unknown): Promise<unknown> {
    const { crypto } = this.basics;
    const path = this.prefix + route;
    let requestID = "";
    const response = await this.retrying(async () => {
      requestID = crypto.newRequestID();
      const plaintext = new TextEncoder().encode(body === undefined ? "" : JSON.stringify(body));
      return fetch(path, {
        method,
        headers: this.headers({ "X-Obsignet-Request": requestID }),
        body: method === "GET" ? undefined : await crypto.sealRequest(this.secret, requestID, method, path, plaintext),
      });
    });
    if (response.status === 204) return null;
    const sealed = new Uint8Array(await response.arrayBuffer());
    return JSON.parse(new TextDecoder().decode(await crypto.openResponse(this.secret, requestID, method, path, sealed)));
  }

  /** Gives a Stored Version without a thumbnail this one, a base64 JPEG; the Owner's only (#339). */
  async addThumbnail(entry: string, version: string, jpeg: string): Promise<void> {
    await this.send("PUT", `/entries/${entry}/versions/${version}/thumbnail`, { thumbnail: jpeg });
  }

  /** Tells the Gateway the Owner was shown a file read in the background, so it counts as opened (#548). */
  async opened(entry: string): Promise<void> {
    await this.send("POST", `/entries/${entry}/opened`);
  }

  /** A Version's thumbnail, as a JPEG. */
  async thumbnail(entry: string, version: string): Promise<Uint8Array<ArrayBuffer>> {
    const path = `${this.prefix}/entries/${entry}/versions/${version}/thumbnail`;
    const sealed = new Uint8Array(await (await this.retrying(() => fetch(path, { headers: this.headers() }))).arrayBuffer());
    return await this.basics.crypto.openDownload(this.secret, path, version, 0, sealed);
  }

  /** Every page of a listing: a folder's children ("root" is the space's root), or the Trash. */
  async list(path: string): Promise<Entry[]> {
    return (await this.listing(path)).entries;
  }

  /** list, with the listed folder's Totals; onPage sees what has come so far, after each page but the last. */
  async listing(path: string, onPage?: (sofar: Listed) => void): Promise<Listed> {
    const listed: Listed = { entries: [] };
    let cursor: Cursor | null = null;
    do {
      const page: Page = await this.call<Page>("POST", path, { cursor, limit: 1000 });
      listed.entries.push(...page.entries);
      listed.size ??= page.size;
      listed.versions_size ??= page.versions_size;
      cursor = page.cursor;
      if (cursor) onPage?.({ ...listed, entries: [...listed.entries], partial: true });
    } while (cursor);
    return listed;
  }

  /**
   * Uploads file, sealing each Upload Part in the browser, and protecting it
   * first if protection is given. A Part that fails is retried from the
   * offset the Gateway reports, a few times; one the Gateway is too busy for
   * is retried after its Retry-After, and one it has no room for after
   * ROOM_WAIT, however often. onProgress says when it is waiting for room.
   */
  async upload(
    file: Source,
    create: NewUpload,
    onProgress: (sent: number, waiting?: boolean) => void,
    protection?: Protection,
    signal?: AbortSignal, // cancels it: a half-sent upload is deleted at once (#325)
  ): Promise<Created> {
    if (signal?.aborted) throw new Cancelled();
    const created = await this.call<Created>("POST", "/uploads", create);
    if (!created.upload) return created;
    const path = `${this.prefix}/uploads/${created.upload}`;
    let offset = 0;
    for (let failures = 0; ; ) {
      if (signal?.aborted) {
        await this.retrying(() => fetch(path, { method: "DELETE", headers: this.headers() })).catch(() => {}); // else it expires in 24 hours
        throw new Cancelled();
      }
      try {
        const parts = protection
          ? this.basics.crypto.sealProtectedParts(this.secret, created.upload, file, protection.key, protection.header, offset)
          : this.basics.crypto.sealUploadParts(this.secret, created.upload, file, offset);
        for await (const part of parts) {
          if (signal?.aborted) throw new Cancelled();
          const response = await this.retrying(() =>
            fetch(path, { method: "PATCH", headers: this.headers({ "Upload-Offset": String(part.offset) }), body: part.sealed, signal }),
          );
          offset = Number(response.headers.get("Upload-Offset"));
          onProgress(offset);
        }
        return created;
      } catch (err) {
        if (signal?.aborted) continue; // deleted at the top of the loop
        // 503: the Gateway is busy (too many Parts at once, #196); wait as told, as often as it takes.
        const busy = err instanceof GatewayError && err.status === 503;
        // 507: Staging is full; wait for the Gateway to Store what it has, however long (#317).
        const full = err instanceof GatewayError && err.full;
        if (busy) await sleep(err.retryAfter || 5, signal);
        else if (full) {
          onProgress(offset, true);
          await sleep(ROOM_WAIT, signal);
        } else if ((err instanceof GatewayError && err.status !== 409 && err.status < 500) || ++failures > 3) throw err;
        offset = Number((await this.retrying(() => fetch(path, { method: "HEAD", headers: this.headers() }))).headers.get("Upload-Offset"));
      }
    }
  }

  /**
   * Reads a Version from start up to end (exclusive, or its end), at most
   * 8 MiB per response, opening it in the browser. It returns the range
   * read and the Version's size. A read in the background, one the Owner
   * didn't ask to see, doesn't count as opening the file (#548).
   */
  async read(entry: string, version: string, start: number, end?: number, background = false): Promise<{ data: Uint8Array<ArrayBuffer>; size: number }> {
    const path = `${this.prefix}/entries/${entry}/versions/${version}`;
    const range = end === undefined ? `bytes=${start}-` : `bytes=${start}-${end - 1}`;
    const quiet: Record<string, string> = background ? { "X-Obsignet-Background": "1" } : {};
    const response = await this.retrying(() => fetch(path, { headers: this.headers({ Range: range, ...quiet }) }));
    const size = Number(response.headers.get("X-Obsignet-Range")?.split("/")[1] ?? 0);
    const sealed = new Uint8Array(await response.arrayBuffer());
    return { data: await this.basics.crypto.openDownload(this.secret, path, version, start, sealed), size };
  }
}

/**
 * For one upload batch: whether a folder of the session's space already
 * holds a file of this name and size. Each folder is listed once, so running
 * a batch again skips what it already uploaded instead of asking about every
 * clash (#318). A folder that can't be listed holds nothing.
 */
export function alreadyThere(session: Session): (folderID: string, name: string, size: number) => Promise<boolean> {
  const listed = new Map<string, Promise<Entry[]>>();
  return async (folderID, name, size) => {
    if (!listed.has(folderID)) listed.set(folderID, session.list(`/entries/${folderID}/children`).catch(() => []));
    const same = name.normalize("NFC");
    return (await listed.get(folderID)!).some((entry) => !entry.folder && entry.size === size && entry.name.normalize("NFC") === same);
  };
}

/** Finds the folder at path under parent without making any: null if some part isn't there. */
export function folderFinder(session: Session): (parent: string, path: string[]) => Promise<string | null> {
  const listed = new Map<string, Promise<Entry[]>>();
  return async (parent, path) => {
    let id: string | null = parent;
    for (const name of path) {
      if (!listed.has(id)) listed.set(id, session.list(`/entries/${id || "root"}/children`));
      const same = name.normalize("NFC");
      id = (await listed.get(id)!).find((entry) => entry.folder && entry.name.normalize("NFC") === same)?.id ?? null;
      if (id === null) return null;
    }
    return id;
  };
}

/** System clutter a picked folder carries that isn't the Owner's: macOS and Windows folder metadata (#319). */
export const clutter = (name: string) => name === ".DS_Store" || name.startsWith("._") || name === "Thumbs.db" || name === "desktop.ini";


/** How uploads in a space ask for a File Password (internal/vault/settings.go). */
export type Asking = "always" | "optional";

/** How new files are kept on the Storage Accounts (#362): coded Data+Parity, or One copy. */
export interface Scheme {
  data?: number;
  parity?: number;
  copies?: number;
}

export const sameScheme = (a: Scheme, b: Scheme) => (a.data ?? 0) === (b.data ?? 0) && (a.parity ?? 0) === (b.parity ?? 0) && (a.copies ?? 0) === (b.copies ?? 0);

/** "4+2", or "One copy". */
export const schemeName = (scheme: Scheme) => (scheme.copies ? "One copy" : `${scheme.data}+${scheme.parity}`);

/** How many stored bytes converting to a space's protection would convert (#626). */
export const unconverted = ({ scheme, offered, convertBytes }: { scheme: Scheme; offered: Scheme[]; convertBytes: number[] }) => convertBytes[offered.findIndex((each) => sameScheme(each, scheme))] ?? 0;

/** What a scheme survives, as a sentence fragment. */
export const survives = (scheme: Scheme) => (scheme.copies ? "Losing its account loses the file" : scheme.parity === 1 ? "Any 1 account can be lost" : `Any ${scheme.parity} accounts can be lost`);

/**
 * How a coded scheme spreads over this many accounts with room, Telegram
 * among them (#465, #543), as the Gateway places pieces: one per
 * account while there are enough, then up to parity each. lost is how many
 * accounts any of which can be lost; short, how many more accounts it needs
 * for one piece each; copies, that there are too few even doubled up, so new
 * files are kept as copies.
 */
export function spread(scheme: Scheme, places: number): { lost: number; short: number; copies: boolean } {
  const onAccounts = scheme.data! + scheme.parity!;
  const short = Math.max(0, onAccounts - places);
  if (short === 0) return { lost: scheme.parity!, short, copies: false };
  if (places * scheme.parity! < onAccounts) return { lost: 0, short, copies: true };
  const low = Math.floor(onAccounts / places);
  const counts = [...Array(places)].map((_, i) => (i < onAccounts % places ? low + 1 : low));
  counts.sort((a, b) => b - a);
  let lost = 0;
  for (let held = 0; lost < counts.length && held + counts[lost] <= scheme.parity!; lost++) held += counts[lost];
  return { lost, short, copies: false };
}

/** What a scheme survives with the accounts there are now (#465). */
export function survivesNow(scheme: Scheme, places: number): string {
  if (scheme.copies) return survives(scheme);
  const now = spread(scheme, places);
  const more = `${now.short} more ${now.short === 1 ? "account" : "accounts"}`;
  if (now.copies) return `Kept as copies until ${more} ${now.short === 1 ? "has" : "have"} room`;
  if (now.short === 0) return survives(scheme);
  const lost = now.lost === 0 ? "No account can be lost" : now.lost === 1 ? "Any 1 account can be lost" : `Any ${now.lost} accounts can be lost`;
  return `${lost} for now, ${scheme.parity} with ${more}`;
}

/** The space it takes, against the file's own size. */
export const spaceUse = (scheme: Scheme) =>
  scheme.copies ? "1× the space" : `${((scheme.data! + scheme.parity!) / scheme.data!).toLocaleString(undefined, { maximumFractionDigits: 2 })}× the space`;

/** What one account holds of a file or folder (#470). */
export type Holding = { bytes: number; pieces?: number; copies?: number };

/** Where an Entry is, by account ID, and for a Stored file how it is kept and the protection chosen for it (#662). */
export type StoredAs = { held: Record<string, Holding>; kept?: Scheme[]; chosen?: Scheme };

/** What a file's label says (#662). */
export type FileState = "staged" | "less" | "stored";
export const fileState = (entry: Pick<Entry, "state" | "less_protected">): FileState => (entry.state === "stored" && entry.less_protected ? "less" : entry.state);

/** How a Stored file is kept, one line each, and when that is less than chosen, what is missing (#662). */
export function keptLines({ kept = [], chosen }: StoredAs, less: boolean): string[] {
  const name = (scheme: Scheme) => (scheme.copies && scheme.copies > 1 ? `${scheme.copies} copies` : schemeName(scheme));
  const safe = (scheme: Scheme) => survives(scheme.copies && scheme.copies > 1 ? { data: 1, parity: scheme.copies - 1 } : scheme).toLowerCase();
  if (!less) return kept.map((scheme) => `${name(scheme)}: ${safe(scheme)}`);
  const asChosen = chosen && kept.every((scheme) => sameScheme(scheme, chosen));
  return [`Now: ${kept.map(name).join(", ")}`, ...(chosen && !asChosen ? [`Chosen: ${name(chosen)}`] : ["Part of it shares an account, or is on one being drained or removed"])];
}

/**
 * Stored on, a line per account: how much it holds, most first;
 * a file's also says its pieces or copies. "" is Telegram. Sizes come
 * through size, so this stays free of the UI.
 */
export function storedOn(held: Record<string, Holding>, file: boolean, size: (bytes: number) => string, label: (id: string) => string = (id) => id || "Telegram"): string[] {
  const accounts = Object.entries(held).sort(([a, x], [b, y]) => y.bytes - x.bytes || a.localeCompare(b));
  if (accounts.length === 0) return [file ? "Not on the accounts yet" : "Nothing stored yet"];
  const count = (n: number, one: string, many: string) => (n === 1 ? one : `${n} ${many}`);
  return accounts.map(([account, holding]) => {
    const what = [
      ...(file && holding.pieces ? [count(holding.pieces, "1 piece", "pieces")] : []),
      ...(file && holding.copies ? [count(holding.copies, "a copy", "copies")] : []),
    ];
    return [label(account), ...what, size(holding.bytes)].join(" · ");
  });
}

/** What an account shows as: its name, or its ID, Telegram's "" as Telegram (#457). */
export const accountLabel = (account: Pick<Account, "id" | "name">) => account.name || account.id || "Telegram";

/** The service an account type signs in to, as its login is worded: "Google" for "drive" (#555). */
export const serviceOf = (type?: string) => (type === "koofr" ? "Koofr" : !type || type === "telegram" ? "Telegram" : "Google");

/** The other listed accounts of the same type on the same login as account, by label: added twice before #489 refused it. */
export function sameLogin(accounts: Account[], account: Account): string[] {
  const email = account.email?.toLowerCase();
  if (!email || account.removed) return [];
  return accounts.filter((other) => other.id !== account.id && !other.removed && other.type === account.type && other.email?.toLowerCase() === email).map(accountLabel);
}

/** How One copy files go among a folder's ticked accounts (#550). */
export type OneCopyRule = "order" | "spread";

/** Whether an account can be picked to take new files: for a Compartment, a folder's One copy files, or the order (#543); never the archive account (#546). */
export const placeable = (account: Account) => !account.removed && !account.archive;

/** ids with the one at index moved by one place, up for -1 and down for 1; unchanged at either end (#543). */
export function movedBy(ids: string[], index: number, by: -1 | 1): string[] {
  const to = index + by;
  if (to < 0 || to >= ids.length) return ids;
  const next = [...ids];
  [next[index], next[to]] = [next[to], next[index]];
  return next;
}

/** Labels account IDs by what they show as, given the status's accounts (#457). */
export function namesOf(accounts: Account[] | undefined): (id: string) => string {
  const named = new Map((accounts ?? []).map((account) => [account.id, accountLabel(account)]));
  return (id) => named.get(id) ?? (id || "Telegram");
}
