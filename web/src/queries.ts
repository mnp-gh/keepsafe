import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  accountCode,
  accountPassword,
  addGoogle,
  addKoofr,
  addTelegram,
  addGuest,
  asking,
  changeAccountPassword,
  closeSecure,
  compartments,
  confirmKey,
  emptyTrash,
  makeCompartment,
  newKeyB,
  protection,
  purgeEntry,
  removeAccount,
  removeBackend,
  removeUnlockPasskey,
  renameAccount,
  mirrorCompartment,
  renameCompartment,
  restoreEntry,
  restoreVersion,
  setAccountOrder,
  setAccounts,
  setArchive,
  setAsking,
  setDraining,
  retryAccount, setJournal, testSpeed,
  setLimit,
  setMirror,
  setMirrorTarget,
  setArchived,
  setColdTier,
  setNeverCold,
  setOneCopy,
  setOneCopyWhere,
  setScheme,
  shredCompartment,
  stored,
  versions,
  type AccountStep,
} from "./api";
import { status, unlockPasskey, type Asking, type Compartment, type Entry, type OneCopyRule, type Scheme, type Session } from "./gateway";
import { setUp } from "./passkey";

/** Every query's key. A space is "drive" or a Compartment's ID, as Session.space gives it. */
export const keys = {
  status: ["status"] as const,
  compartments: ["compartments"] as const,
  passkey: ["passkey"] as const,
  asking: (space: string) => ["settings", space] as const,
  protection: (space: string) => ["protection", space] as const,
  children: (space: string, folder: string) => ["children", space, folder] as const,
  trash: (space: string) => ["trash", space] as const,
  versions: (entry: string) => ["versions", entry] as const,
  stored: (space: string, entry: string, version: string | undefined) => ["stored", space, entry, version] as const,
  thumbnail: (entry: string, version: string) => ["thumbnail", entry, version] as const,
};

const refreshStatus = (client: QueryClient) => client.invalidateQueries({ queryKey: keys.status });
const refreshCompartments = (client: QueryClient) => client.invalidateQueries({ queryKey: keys.compartments });

/** The Gateway's status; enabled and refetchInterval as a screen needs them. */
export function useStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({ queryKey: keys.status, queryFn: status, ...options });
}

/** Every Compartment this session may see, closed secure ones included. */
export function useAllCompartments(session: Session) {
  return useQuery({ queryKey: keys.compartments, queryFn: () => compartments(session) });
}

/** The Compartments that can be opened: a closed secure one has no name until phrase C is typed. */
export function useCompartments(session: Session, enabled = true) {
  return useQuery({ queryKey: keys.compartments, queryFn: () => compartments(session), select: (all: Compartment[]) => all.filter((each) => !each.closed), enabled });
}

/** How uploads in the session's space ask for a File Password. */
export function useAsking(session: Session, space: string, enabled = true) {
  return useQuery({ queryKey: keys.asking(space), queryFn: () => asking(session), enabled });
}

/** A space's protection (#362), for the Owner. */
export function useProtection(session: Session, space: string, enabled = true) {
  return useQuery({ queryKey: keys.protection(space), queryFn: () => protection(session), enabled, refetchInterval: (query) => (query.state.data?.convert ? 10_000 : false) });
}

/** The passkey-sealed record the Gateway keeps, or null (ADR-0013). */
export function usePasskey() {
  return useQuery({ queryKey: keys.passkey, queryFn: unlockPasskey });
}

/** A file's Versions, newest first. */
export function useVersions(session: Session, entry: Entry) {
  return useQuery({ queryKey: keys.versions(entry.id), queryFn: async () => (await versions(session, entry.id)).reverse() });
}

/** What each account holds of an Entry (#470). */
export function useStored(session: Session, entry: Entry, enabled: boolean) {
  return useQuery({ queryKey: keys.stored(session.space, entry.id, entry.version), queryFn: () => stored(session, entry.id), enabled });
}

/** Sets how uploads in a space ask for a File Password. */
export function useSetAsking(session: Session, space: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (to: Asking) => setAsking(session, to), onSuccess: () => client.invalidateQueries({ queryKey: keys.asking(space) }) });
}

/** Sets how new files in a space are kept, and whether stored ones are converted too (#626); done once its protection is fetched again. */
export function useSetScheme(session: Session, space: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ to, convert }: { to: Scheme; convert: boolean }) => setScheme(session, to, convert),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: keys.protection(space) });
      void refreshStatus(client);
    },
  });
}

/** Limits a Compartment to these accounts (#424); done once its protection is fetched again. */
export function useSetAccounts(session: Session, space: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ accounts, where }: { accounts: string[]; where?: OneCopyRule }) => setAccounts(session, accounts, where),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: keys.protection(space) });
      void refreshStatus(client);
      void refreshCompartments(client);
    },
  });
}

/** Closes the secure Compartments; done once the status and Compartments are fetched again. */
export function useCloseSecure(session: Session) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      await closeSecure(session.in());
      session.forgetSecure();
    },
    onSuccess: () => Promise.all([refreshStatus(client), refreshCompartments(client)]),
  });
}

/** Opens the secure Compartments with phrase C; done once the status and Compartments are fetched again. */
export function useOpenSecure(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (phrase: string) => session.openSecure(phrase), onSuccess: () => Promise.all([refreshStatus(client), refreshCompartments(client)]) });
}

/** Makes a Compartment, then sets it to offer a File Password if not always; done once the Compartments are fetched again. */
export function useMakeCompartment(session: Session) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async ({ name, secure, always }: { name: string; secure: boolean; always: boolean }) => {
      const made = await makeCompartment(session.in(undefined, secure), name, secure);
      if (!always) await setAsking(session.in(made, secure), "optional");
    },
    onSuccess: () => refreshCompartments(client),
  });
}

/** Shares a Compartment with a Guest; done once the Compartments are fetched again. */
export function useAddGuest(session: Session, compartment: Compartment) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (email: string) => addGuest(session.in(undefined, !!compartment.secure), compartment.id, email), onSuccess: () => refreshCompartments(client) });
}

/** Mirrors a whole Compartment, or stops; the list is fetched again after. */
export function useMirrorCompartment(session: Session, compartment: Compartment) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (on: boolean) => mirrorCompartment(session.in(undefined, !!compartment.secure), compartment.id, on),
    onSuccess: () => void refreshCompartments(client),
  });
}

/** Renames a Compartment; the Compartments are fetched again after. */
export function useRenameCompartment(session: Session, compartment: Compartment) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => renameCompartment(session.in(undefined, !!compartment.secure), compartment.id, name),
    onSuccess: () => void refreshCompartments(client),
  });
}

/** Shreds a Compartment; the Compartments are fetched again after. */
export function useShredCompartment(session: Session, compartment: Compartment) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => shredCompartment(session.in(undefined, !!compartment.secure), compartment.id, name),
    onSuccess: () => void refreshCompartments(client),
  });
}

/** Makes phrase B (#265), shown once. */
export function useNewKeyB(session: Session) {
  return useMutation({ mutationFn: () => newKeyB(session) });
}

/** Confirms phrase B or C with three of its words. */
export function useConfirmKey(session: Session, letter: "b" | "c") {
  return useMutation({ mutationFn: (words: Record<number, string>) => confirmKey(session, letter, words) });
}

/** Sets up Passkey Unlock over the phrases; the record is fetched again after. */
export function useSetUpPasskey(session: Session) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ phrases, reuse }: { phrases: string; reuse?: Uint8Array<ArrayBuffer> }) => setUp(session, phrases, reuse),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.passkey }),
  });
}

/** Removes Passkey Unlock; the record is fetched again after. */
export function useRemovePasskey(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: () => removeUnlockPasskey(session), onSuccess: () => void client.invalidateQueries({ queryKey: keys.passkey }) });
}

/** After phrase B is added (#265): the status and passkey record are fetched again. */
export function useRefreshAfterPhraseB() {
  const client = useQueryClient();
  return () => {
    void refreshStatus(client);
    void client.invalidateQueries({ queryKey: keys.passkey });
  };
}

/** After phrase C is made: the status is fetched again, a promise of it done. */
export function useRefreshStatus() {
  const client = useQueryClient();
  return () => refreshStatus(client);
}

/** Removes a Storage Account for good; done once the status is fetched again, whether it worked or not. */
export function useRemoveAccount(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ account, name }: { account: string; name?: string }) => removeAccount(session.in(), account, name), onSettled: () => refreshStatus(client) });
}

/** Removes Telegram, the drive's own, confirmed by its name as typed; the status is fetched again after. */
export function useRemoveBackend(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (name: string) => removeBackend(session.in(), name), onSettled: () => refreshStatus(client) });
}

/** Starts adding a Google Drive account: the sign-in page to go to. */
export function useAddGoogle(session: Session) {
  return useMutation({ mutationFn: (id: string) => addGoogle(session.in(), id, `${location.origin}/oauth/google`) });
}

/** Adds a Koofr account; the status is fetched again after. */
export function useAddKoofr(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ id, email, password }: { id: string; email: string; password: string }) => addKoofr(session.in(), id, email, password), onSuccess: () => void refreshStatus(client) });
}

/** The steps of adding a Telegram account (#544); the status is fetched again once one is added. */
export function useAddTelegram(session: Session) {
  const client = useQueryClient();
  const added = (step: AccountStep) => (step.id && void refreshStatus(client), step);
  return {
    start: useMutation({ mutationFn: ({ id, phone }: { id: string; phone: string }) => addTelegram(session.in(), id, phone) }),
    code: useMutation({ mutationFn: ({ token, code }: { token: string; code: string }) => accountCode(session.in(), token, code).then(added) }),
    password: useMutation({ mutationFn: ({ token, password }: { token: string; password: string }) => accountPassword(session.in(), token, password).then(added) }),
  };
}

/** Marks Telegram draining, or not; the status is fetched again after. */
export function useSetDraining(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (on: boolean) => setDraining(session.in(), account, on), onSuccess: () => void refreshStatus(client) });
}

/** Keeps the drive's Journal on an account, or no longer (#554); the status is fetched again after. */
export function useSetJournal(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (on: boolean) => setJournal(session.in(), account, on), onSuccess: () => void refreshStatus(client) });
}

/** Changes an account's password; the status is fetched again after. */
export function useChangeAccountPassword(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (password: string) => changeAccountPassword(session.in(), account, password), onSuccess: () => void refreshStatus(client) });
}

/** Starts a speed test of an account (#615); pending until the status says it runs. */
export function useTestSpeed(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: () => testSpeed(session.in(), account), onSuccess: () => refreshStatus(client) });
}

/** Tries an account whose login was refused again at once (#598); the status is fetched again after. */
export function useRetryAccount(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: () => retryAccount(session.in(), account), onSettled: () => void refreshStatus(client) });
}

/** Chooses the drive's archive account, or none; the status is fetched again after. */
export function useSetArchive(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (account: string | null) => setArchive(session.in(), account), onSuccess: () => void refreshStatus(client) });
}

/** Sends the Mirror to the archive account or the bucket; the status is fetched again after. */
export function useSetMirrorTarget(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (archive: boolean) => setMirrorTarget(session.in(), archive), onSuccess: () => void refreshStatus(client) });
}

/** Sets the drive's cold tier, and on turning it off whether the cold files stay; everything is fetched again after. */
export function useSetColdTier(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ months, leave }: { months: number; leave?: boolean }) => setColdTier(session.in(), months, leave), onSuccess: () => void refreshAll(client) });
}

/** Sets an account's limit; the status is fetched again after. */
export function useSetLimit(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (bytes: number) => setLimit(session.in(), account, bytes), onSuccess: () => void refreshStatus(client) });
}

/** Sets the drive's account order; the status is fetched again after. */
export function useSetAccountOrder(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (accounts: string[]) => setAccountOrder(session.in(), accounts), onSuccess: () => void refreshStatus(client) });
}

/** Renames an account; the status is fetched again after. */
export function useRenameAccount(session: Session, account: string) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (name: string) => renameAccount(session.in(), account, name), onSuccess: () => void refreshStatus(client) });
}

const refreshAll = (client: QueryClient) => client.invalidateQueries();

/** Turns a folder's Mirror on or off; everything is fetched again after. */
export function useSetMirror(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (on: boolean) => setMirror(session, entry.id, on), onSuccess: () => void refreshAll(client) });
}

/** Whether a folder's new files keep one copy; everything is fetched again after. */
export function useSetOneCopy(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (on: boolean) => setOneCopy(session, entry.id, on), onSuccess: () => void refreshAll(client) });
}

/** Whether a folder's files are archived, and on turning it off whether those already archived stay; everything is fetched again after. */
export function useSetArchived(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ on, leave }: { on: boolean; leave?: boolean }) => setArchived(session, entry.id, on, leave), onSuccess: () => void refreshAll(client) });
}

/** Whether a folder's files are kept from going cold; everything is fetched again after. */
export function useSetNeverCold(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (on: boolean) => setNeverCold(session, entry.id, on), onSuccess: () => void refreshAll(client) });
}

/** Where a folder's new files go; everything is fetched again after. */
export function useSetOneCopyWhere(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: ({ accounts, where }: { accounts: string[]; where: OneCopyRule }) => setOneCopyWhere(session, entry.id, accounts, where), onSuccess: () => void refreshAll(client) });
}

/** Makes an earlier Version the newest again; everything is fetched again after, whether it worked or not. */
export function useRestoreVersion(session: Session, entry: Entry) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (version: string) => restoreVersion(session, entry.id, version), onSettled: () => void refreshAll(client) });
}

/** Brings an Entry back from the Trash; done once everything is fetched again, whether it worked or not. */
export function useRestoreEntry(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (entry: string) => restoreEntry(session, entry), onSettled: () => refreshAll(client) });
}

/** Deletes an Entry in the Trash for good; done once everything is fetched again, whether it worked or not. */
export function usePurgeEntry(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: (entry: string) => purgeEntry(session, entry), onSettled: () => refreshAll(client) });
}

/** Empties the space's Trash; done once everything is fetched again, whether it worked or not. */
export function useEmptyTrash(session: Session) {
  const client = useQueryClient();
  return useMutation({ mutationFn: () => emptyTrash(session), onSettled: () => refreshAll(client) });
}
