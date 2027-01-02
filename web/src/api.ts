import { GatewayError, sleep, status, type Asking, type Compartment, type Copied, type Holding, type LeftAlone, type Listed, type OnClash, type OneCopyRule, type Placed, type Scheme, type Session, type Version } from "./gateway";
import type { PasskeyRecord } from "./passkey";

/** The Compartments this session may see: every one for the Owner, a Guest's own for a Guest. */
export async function compartments(session: Session): Promise<Compartment[]> {
  const list = async (secure: boolean) => {
    for (;;) {
      try {
        return await session.in(undefined, secure).call<{ compartments: Compartment[] }>("POST", "/compartments/list");
      } catch (err) {
        if (!(err instanceof GatewayError && err.status === 503)) throw err;
        await sleep(2);
      }
    }
  };
  let answer;
  try {
    answer = await list((await status()).secure === "open");
  } catch (err) {
    if (!(err instanceof GatewayError && err.status === 423)) throw err;
    answer = await list(false);
  }
  const listed = answer.compartments;
  session.knowSecure(listed);
  return listed;
}

/** Makes a Compartment, secure if asked (#250), and gives its ID. */
export async function makeCompartment(session: Session, name: string, secure: boolean): Promise<string> {
  return (await session.call<{ id: string }>("POST", "/compartments", { name, secure })).id;
}

/** Shares a Compartment with a Guest. */
export const addGuest = (session: Session, compartment: string, email: string) => session.send("POST", `/compartments/${compartment}/guests`, { email });

/** Renames a Compartment. */
export const renameCompartment = (session: Session, compartment: string, name: string) => session.send("POST", `/compartments/${compartment}/rename`, { name });

/** Mirrors a whole Compartment, or stops (#546). */
export const mirrorCompartment = (session: Session, compartment: string, on: boolean) => session.send(on ? "PUT" : "DELETE", `/compartments/${compartment}/mirror`);

/** Shreds a Compartment; name is its name as typed to confirm. */
export const shredCompartment = (session: Session, compartment: string, name: string) => session.send("DELETE", `/compartments/${compartment}`, { name });

/** Closes the secure Compartments until phrase C is typed again. */
export const closeSecure = (session: Session) => session.send("POST", "/secure/close");

/** A space's protection; for a Compartment on the Storage Accounts, also the only accounts it keeps files on, empty for every one (#424), and how its One copy files go among them (#573). */
export async function protection(session: Session): Promise<{ scheme: Scheme; offered: Scheme[]; accounts?: string[]; where?: OneCopyRule; places: number; convert: boolean; convertBytes: number[] }> {
  const got = await session.call<{ scheme: Scheme; offered?: Scheme[]; accounts?: string[]; where?: OneCopyRule; places?: number; convert?: boolean; convert_bytes?: number[] }>("POST", "/settings");
  return { scheme: got.scheme, offered: got.offered ?? [], accounts: got.accounts, where: got.where, places: got.places ?? 0, convert: !!got.convert, convertBytes: got.convert_bytes ?? [] };
}

/** Sets how new files in a space are kept (#362), and whether stored ones are converted to it too (#626). */
export const setScheme = (session: Session, to: Scheme, convert: boolean) => session.send("PUT", "/settings", { scheme: to, convert });

/** Limits a Compartment to these accounts; none for every one (#424). */
export const setAccounts = (session: Session, accounts: string[], where?: OneCopyRule) => session.send("PUT", "/settings", { accounts, where });

/** How uploads in a space ask for a File Password. */
export async function asking(session: Session): Promise<Asking> {
  return (await session.call<{ asking: Asking }>("POST", "/settings")).asking;
}

/** Sets how uploads in a space ask for a File Password. */
export const setAsking = (session: Session, to: Asking) => session.send("PUT", "/settings", { asking: to });

/** A folder's children, every page ("root" is the space's root), with its Totals; onPage sees each page but the last as it comes. */
export const children = (session: Session, folder: string, onPage?: (sofar: Listed) => void) => session.listing(`/entries/${folder}/children`, onPage);

/** The space's Trash. */
export const trash = (session: Session) => session.list("/trash");

/** Makes a folder in parent ("root" is the space's root). */
export const newFolder = (session: Session, parent: string, name: string, onClash: OnClash) => session.call<Placed>("POST", `/entries/${parent}/folders`, { name, on_clash: onClash });

/** Renames an Entry. */
export const renameEntry = (session: Session, entry: string, name: string, onClash: OnClash) => session.send("POST", `/entries/${entry}/rename`, { name, on_clash: onClash });

/** Moves an Entry into another folder of its space. */
export const moveEntry = (session: Session, entry: string, parent: string, onClash: OnClash) => session.send("POST", `/entries/${entry}/move`, { parent, on_clash: onClash });

/** Copies an Entry into a folder of another space, in the background; "" is the drive. */
export const copyEntry = (session: Session, from: { compartment: string; entry: string }, to: { compartment: string; parent: string }, onClash: OnClash) =>
  session.call<Copied>("POST", "/copies", { from, to, on_clash: onClash });

/** Moves Entries to the Trash, each one it can (#287). */
export const trashEntries = (session: Session, entries: string[]) => session.call<LeftAlone>("POST", "/entries/trash", { entries });

/** Brings Entries back from the Trash, each one it can (#287). */
export const restoreEntries = (session: Session, entries: string[]) => session.call<LeftAlone>("POST", "/entries/restore", { entries });

/** Brings one Entry back from the Trash. */
export const restoreEntry = (session: Session, entry: string) => session.send("POST", `/entries/${entry}/restore`);

/** Deletes an Entry in the Trash for good. */
export const purgeEntry = (session: Session, entry: string) => session.send("POST", `/entries/${entry}/purge`);

/** Deletes everything in the space's Trash for good. */
export const emptyTrash = (session: Session) => session.send("DELETE", "/trash");

/** A file's Versions, oldest first. */
export async function versions(session: Session, entry: string): Promise<Version[]> {
  return (await session.call<{ versions: Version[] }>("GET", `/entries/${entry}/versions`)).versions;
}

/** Makes an earlier Version the newest again. */
export const restoreVersion = (session: Session, entry: string, version: string) => session.send("POST", `/entries/${entry}/versions/${version}/restore`);

/** Turns a folder's Mirror on or off. */
export const setMirror = (session: Session, entry: string, on: boolean) => session.send(on ? "PUT" : "DELETE", `/entries/${entry}/mirror`);

/** Whether a folder's new files keep one copy (#362). */
export const setOneCopy = (session: Session, entry: string, on: boolean) => session.send("PUT", `/entries/${entry}/one-copy`, { one_copy: on });

/** Where a folder's new files go first, and its One copy files among them (#482, #573). */
export const setOneCopyWhere = (session: Session, entry: string, accounts: string[], where: OneCopyRule) => session.send("PUT", `/entries/${entry}/one-copy-where`, { accounts, where });

/** Whether a folder's files go to the archive account (#547); turning it off with leave keeps those already archived there. */
export const setArchived = (session: Session, entry: string, archive: boolean, leave = false) => session.send("PUT", `/entries/${entry}/archive`, { archive, leave_archived: leave });

/** What each account holds of an Entry (#470), by account ID, "" for Telegram. */
export async function stored(session: Session, entry: string): Promise<Record<string, Holding>> {
  return (await session.call<{ held: Record<string, Holding> }>("POST", `/entries/${entry}/stored`)).held;
}

/**
 * For one folder upload: the ID of the folder at path under parent ("" is
 * the space's root), making each part that is missing and reusing a folder
 * already there with the same name, so uploading a folder again fills it in
 * (#319). Each folder is looked up or made once.
 */
export function folderMaker(session: Session): (parent: string, path: string[]) => Promise<string> {
  const made = new Map<string, Promise<string>>();
  const one = (parent: string, name: string) => {
    const key = `${parent}/${name.normalize("NFC")}`;
    if (!made.has(key))
      made.set(
        key,
        (async () => {
          const listed = await session.list(`/entries/${parent || "root"}/children`);
          const there = listed.find((entry) => entry.folder && entry.name.normalize("NFC") === name.normalize("NFC"));
          return there?.id ?? (await newFolder(session, parent || "root", name, "")).entry;
        })(),
      );
    return made.get(key)!;
  };
  return async (parent, path) => {
    let id = parent;
    for (const name of path) id = await one(id, name);
    return id;
  };
}

/** Makes phrase B (#265), shown once; it takes effect at confirmKey. */
export async function newKeyB(session: Session): Promise<string> {
  return (await session.call<{ phrase: string }>("POST", "/key-b")).phrase;
}

/** Confirms phrase B or C with three of its words, by position. */
export const confirmKey = (session: Session, letter: "b" | "c", words: Record<number, string>) => session.send("POST", `/key-${letter}/confirm`, { words });

/** Keeps a passkey-sealed record of the Recovery Phrases (ADR-0013). */
export const saveUnlockPasskey = (session: Session, record: PasskeyRecord & { phrase: string }) => session.send("PUT", "/unlock-passkey", record);

/** Removes the passkey-sealed record: Passkey Unlock is off. */
export const removeUnlockPasskey = (session: Session) => session.send("DELETE", "/unlock-passkey");

/** What removing an account answers: unreached when Obsignet's data on it couldn't be deleted, though it is removed all the same (#545). */
export interface Removal {
  unreached?: boolean;
}

/** Removes a Storage Account for good (#363), deleting Obsignet's data on it (#545). */
export const removeAccount = (session: Session, account: string, name?: string) => session.call<Removal>("POST", `/accounts/${account}/remove`, name === undefined ? undefined : { name });

/** Removes Telegram, the drive's own, for good (#545); name is its name as typed to confirm. */
export const removeBackend = (session: Session, name: string) => session.call<Removal>("POST", "/backend/remove", { name });

/** Starts adding a Google Drive account (#431): the Google sign-in page to send the browser to. */
export async function addGoogle(session: Session, id: string, redirect: string): Promise<string> {
  return (await session.call<{ url: string }>("POST", "/accounts/google", { id, redirect })).url;
}

/** Adds a Koofr account once its login works (#555): 422 for a login Koofr refuses, 409 for an ID taken or a Koofr email already added. */
export const addKoofr = (session: Session, id: string, email: string, password: string) => session.send("POST", "/accounts", { type: "koofr", id, email, password });

/** A step of adding an account that signs in in steps (#544): the sign-in's token, whether a password comes next, or the account added. */
export interface AccountStep {
  token?: string;
  password?: boolean;
  id?: string;
}

/** Starts adding a Telegram account as id (#544): Telegram sends phone a code. */
export const addTelegram = (session: Session, id: string, phone: string) => session.call<AccountStep>("POST", "/accounts", { type: "telegram", id, phone });

/** Answers the code the service sent for the sign-in token names. */
export const accountCode = (session: Session, token: string, code: string) => session.call<AccountStep>("POST", `/accounts/${token}/code`, { code });

/** Answers the password for the sign-in token names. */
export const accountPassword = (session: Session, token: string, password: string) => session.call<AccountStep>("POST", `/accounts/${token}/password`, { password });

/** Marks Telegram draining, or not (#438). */
export const setDraining = (session: Session, account: string, on: boolean) => session.send("PUT", account === "" ? "/backend/draining" : `/accounts/${account}/draining`, { draining: on });

/** Changes a password account's password once the service accepts it (#601): 422 for one it refuses, 429 when it says it was tried too often; neither saves anything. */
export const changeAccountPassword = (session: Session, account: string, password: string) => session.send("PUT", `/accounts/${account}/password`, { password });

/** Tries an account whose login was refused again at once, instead of when its wait is over (#598). */
export const retryAccount = (session: Session, account: string) => session.send("POST", `/accounts/${account}/retry`);

/** Starts a speed test of an account, "" for Telegram: the status has the result (#615). */
export const testSpeed = (session: Session, account: string) => session.send("POST", account === "" ? "/backend/speed-test" : `/accounts/${account}/speed-test`);

/** Keeps the drive's Journal on an account too, "" for Telegram, or no longer (#554): a copy is made in the background. */
export const setJournal = (session: Session, account: string, on: boolean) => session.send("PUT", account === "" ? "/backend/journal" : `/accounts/${account}/journal`, { journal: on });

/** Makes an account, "" for Telegram, the drive's archive account, or leaves it with none for null (#546). */
export const setArchive = (session: Session, account: string | null) => session.send("PUT", "/archive", { account });

/** Sets the drive's cold tier to 3, 6 or 12 months, or off with 0; turning it off with leave keeps the cold files on the archive account (#548). */
export const setColdTier = (session: Session, months: number, leave = false) => session.send("PUT", "/cold-tier", { months, leave_cold: leave });

/** Keeps a folder's files, in it and below, from going cold, or not (#548). */
export const setNeverCold = (session: Session, entry: string, neverCold: boolean) => session.send("PUT", `/entries/${entry}/never-cold`, { never_cold: neverCold });

/** Sends the Mirror to the archive account, or back to the bucket (#546). */
export const setMirrorTarget = (session: Session, archive: boolean) => session.send("PUT", "/mirror-target", { archive });

/** The most Obsignet uses of an account, "" for Telegram, in bytes; 0 for no limit (#443). */
export const setLimit = (session: Session, account: string, bytes: number) => session.send("PUT", account === "" ? "/backend/limit" : `/accounts/${account}/limit`, { bytes });

/** The drive's account order, highest first, "" for Telegram (#543): new pieces go to the highest with room. */
export const setAccountOrder = (session: Session, accounts: string[]) => session.send("PUT", "/accounts/order", { accounts });

/** What an account shows as, "" for Telegram; an empty name shows its ID (#457). */
export const renameAccount = (session: Session, account: string, name: string) => session.send("PUT", account === "" ? "/backend/name" : `/accounts/${account}/name`, { name });
