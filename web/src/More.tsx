// The More tab: the Gateway's state, the File Passwords set this session, the
// pinned fingerprints, Log out and, for the Owner, Lock.
import { useState } from "react";
import { accountLabel, GatewayError, movedBy, namesOf, placeable, sameLogin, schemeName, serviceOf, survives, survivesNow, unconverted, type Account, type Scheme, type Session, type Status as GatewayStatus } from "./gateway";
import { KeptPasswords, type Kept } from "./Password";
import { Barred, ConvertSheet, ProtectionSheet, useAskingToggle } from "./Shared";
import { useAddGoogle, useAddKoofr, useChangeAccountPassword, useProtection, useRemoveAccount, useRemoveBackend, useRenameAccount, useSetAccountOrder, useSetArchive, useSetColdTier, useSetDraining, useSetMirrorTarget, useSetLimit, useRetryAccount, useStatus, useCompartments } from "./queries";
import { pinned } from "./pins";
import { Confirm, Fingerprint, Icon, Sheet, explain, formatStorage as size, useNotice } from "./ui";
import { PasskeySection } from "./PasskeyUnlock";
import { AddTelegramSheet } from "./AddTelegram";
import { PhraseBSection } from "./PhraseB";
import { JournalItem, StopJournal } from "./JournalItem";
import { MovingSection } from "./Moving";
import { Speed, SpeedItem } from "./Speed";
import { AppearanceRow } from "./Appearance";

export function More(props: { session: Session; onLocked: () => void; onLoggedOut: () => void; kept: Kept[]; onClearKept: () => void }) {
  const { session, onLocked, onLoggedOut } = props;
  const [locking, setLocking] = useState(false);
  const [targeting, setTargeting] = useState(false);
  const [loggingOut, setLoggingOut] = useState(false);
  const notice = useNotice();
  const gateway = useStatus({ refetchInterval: 10_000 });
  const waiting = <span className="quiet">{gateway.isError ? `Can't ask: ${explain(gateway.error)}` : "Checking…"}</span>;
  const owner = session.role === "owner";
  const compartments = useCompartments(session, owner);
  const uploads = useAskingToggle(session.in(), "drive", owner);
  const archive = owner ? gateway.data?.accounts?.find((account) => account.archive && !account.removed) : undefined;

  return (
    <>
      <h1 className="section">Gateway</h1>
      <dl className="facts">
        <dt>State</dt>
        <dd>{gateway.data ? (gateway.data.state === "locked" ? "Locked" : "Unlocked") : waiting}</dd>
        {owner && (
          <>
            <dt>Index</dt>
            <dd>{gateway.data?.index ?? waiting}</dd>
            {!archive && (
              <>
                <dt>Mirror</dt>
                <dd>{gateway.data?.mirror ?? waiting}</dd>
              </>
            )}
          </>
        )}
      </dl>
      {archive && (
        <ul className="account-rows">
          <li>
            <button className="account-row" onClick={() => setTargeting(true)} aria-label="Mirror: choose where it goes">
              <span>Mirror</span>
              <span>
                {gateway.data?.mirror ?? waiting}
                <span className="quiet"> · to {gateway.data?.mirror_archive ? accountLabel(archive) : "the bucket"}</span>
              </span>
              <Icon name="chevron" size={20} />
            </button>
          </li>
        </ul>
      )}
      <dl className="facts">
        {owner && (
          <>
            {gateway.data?.staging && (
              <>
                <dt>Staging</dt>
                <dd>
                  {staged(gateway.data.staging)}
                  {gateway.data.staging.files > 0 && allFull(gateway.data.accounts ?? []) && <span className="quiet"> · every account is full, so they wait here</span>}
                  <SavingChanges staging={gateway.data.staging} />
                </dd>
              </>
            )}
            {gateway.data?.reseal && (
              <>
                <dt>Re-seal</dt>
                <dd>{gateway.data.reseal}</dd>
              </>
            )}
          </>
        )}
      </dl>

      {owner && ((gateway.data?.accounts?.length ?? 0) > 0 || (gateway.data?.add_types?.length ?? 0) > 0) && (
        <AccountsSection session={session} accounts={gateway.data!.accounts ?? []} moving={!!gateway.data?.counting || !!gateway.data?.moving?.some((each) => each.from?.includes(""))} archived={gateway.data?.archived} cold={gateway.data?.cold} coldMonths={gateway.data?.cold_months ?? 0} mirrored={gateway.data?.mirrored} mirrorArchive={!!gateway.data?.mirror_archive} protectedRoom={gateway.data!.protected_room ?? 0} lessProtected={gateway.data!.less_protected} counting={!!gateway.data!.counting} filesBytes={gateway.data!.files_bytes} addTypes={gateway.data!.add_types ?? []} />
      )}
      {owner && <MovingSection moving={gateway.data?.moving ?? []} names={namesOf(gateway.data?.accounts)} places={(space) => (space ? (compartments.data?.find((each) => each.id === space)?.name ?? "A secure Compartment") : "The drive")} />}

      {owner && gateway.data?.phrases === 1 && <PhraseBSection session={session} />}

      {owner && <PasskeySection session={session} />}

      {owner && (
        <>
          <h2 className="section">Uploads to the drive</h2>
          <div className="stack">
            <label className="check">
              <input type="checkbox" checked={uploads.always} disabled={!uploads.ready} aria-busy={uploads.pending} onChange={uploads.toggle} />
              Ask for a File Password on every upload
            </label>
            <p className="quiet">{uploads.always ? "Skipping it takes a second tap." : "A File Password is offered, not asked for."} Each Compartment has its own setting, in its ⋯ menu.</p>
          </div>
        </>
      )}

      {props.kept.length > 0 && (
        <>
          <h2 className="section">This session's File Passwords</h2>
          <p className="quiet">Kept in this tab until you Lock, log out or close it.</p>
          <KeptPasswords kept={props.kept} onClear={props.onClearKept} />
        </>
      )}

      <h2 className="section">Pinned fingerprints</h2>
      <p className="quiet">
        Compare these with what <code>obsignet init</code> printed. A changed key is refused.
      </p>
      <dl className="facts">
        <dt>Transport key</dt>
        <dd>{pinned("transport") ? <Fingerprint value={pinned("transport")!} /> : "Not pinned yet"}</dd>
        {owner && (
          <>
            <dt>Unlock Key</dt>
            <dd>{pinned("unlock") ? <Fingerprint value={pinned("unlock")!} /> : "Pinned the next time you Unlock"}</dd>
          </>
        )}
      </dl>

      <h2 className="section">This browser</h2>
      <dl className="facts">
        <dt>Signed in as</dt>
        <dd>
          {session.identity} <span className="quiet">· {owner ? "Owner" : "Guest"}</span>
        </dd>
      </dl>
      <AppearanceRow />
      <div className="stack">
        <button className="button wide" aria-busy={loggingOut} onClick={() => loggingOut || (setLoggingOut(true), session.end().then(onLoggedOut, (err) => (setLoggingOut(false), notice({ text: explain(err) }))))}>
          {loggingOut ? "Logging out…" : "Log out"}
        </button>
        <p className="quiet">Ends this browser's session. The Gateway stays Unlocked.</p>
        {owner && (
          <>
            <button className="button danger wide" onClick={() => setLocking(true)}>
              Lock the Gateway
            </button>
            <p className="quiet">Ends every session and wipes the keys from the Gateway.</p>
          </>
        )}
      </div>
      {targeting && archive && <MirrorTargetSheet session={session} archive={archive} toArchive={!!gateway.data?.mirror_archive} onClose={() => setTargeting(false)} />}
      {locking && (
        <Confirm
          title="Lock the Gateway?"
          body={`Every session ends and the Gateway forgets its keys. You'll need ${gateway.data?.phrases === 2 ? "both Recovery Phrases" : "your 24-word Recovery Phrase"}, or your passkey if Passkey Unlock is on, to Unlock it again.`}
          action="Lock"
          working="Locking…"
          danger
          onConfirm={() => session.lock().then(onLocked, (err) => notice({ text: explain(err) }))}
          onClose={() => setLocking(false)}
        />
      )}
    </>
  );
}

type Held = { files: number; bytes: number };

function HeldRow({ label, held }: { label: string; held: Held }) {
  return (
    <div className="facts-row">
      <dt>{label}</dt>
      <dd>
        <span className="figure">
          {held.files.toLocaleString()} {held.files === 1 ? "file" : "files"}, {size(held.bytes)}
        </span>
      </dd>
    </div>
  );
}

/** The Storage Accounts (#359): the drive's protection (#362) and the room left under it, then each account's room or why it is left out. */
function AccountsSection({ session, accounts, moving, archived, cold, coldMonths, mirrored, mirrorArchive, protectedRoom, lessProtected, counting, filesBytes, addTypes }: { session: Session; accounts: Account[]; moving: boolean; archived?: Held; cold?: Held; coldMonths: number; mirrored?: Held; mirrorArchive: boolean; protectedRoom: number; lessProtected?: number; counting: boolean; filesBytes?: number; addTypes: string[] }) {
  const { data } = useProtection(session.in(), "drive");
  const [choosing, setChoosing] = useState(false);
  const [converting, setConverting] = useState(false);
  const [adding, setAdding] = useState<"choose" | "drive" | "koofr" | "telegram" | null>(null);
  const [ordering, setOrdering] = useState(false);
  const [limiting, setLimiting] = useState<Account | null>(null);
  const [removing, setRemoving] = useState<"list" | Account | null>(null);
  const [archiving, setArchiving] = useState(false);
  const [cooling, setCooling] = useState(false);
  const removal = useRemoveAccount(session);
  const notice = useNotice();
  const live = accounts.filter((account) => !account.removed);
  const removable = live.filter((account) => account.id !== "");
  const remove = (account: Account) => removal.mutateAsync({ account: account.id }).then((answer) => notice({ text: removed(account, answer.unreached) }), (err) => notice({ text: explain(err) }));
  const scheme: Scheme = data?.scheme ?? { data: 4, parity: 2 };
  const archive = live.find((account) => account.archive);
  return (
    <>
      <h2 className="section">Storage Accounts</h2>
      {removable.length === 0 && <p className="quiet">None yet. Files are kept on Telegram until you add some.</p>}
      {removable.length > 0 && (
        <dl className="facts">
          <dt>Protection</dt>
          <dd>
            {schemeName(scheme)} <span className="quiet">· {(data ? survivesNow(scheme, data.places) : survives(scheme)).toLowerCase()}</span>
          </dd>
          {data && !data.convert && unconverted(data) > 0 && (
            <div className="facts-row">
              <dt>Stored files</dt>
              <dd>
                <span className="figure">{size(unconverted(data))}</span> not kept as {schemeName(scheme)}
              </dd>
            </div>
          )}
          {counting && (
            <div className="facts-row">
              <dt>Repair</dt>
              <dd>
                Counting… <span className="quiet">· the repair pass lists every account first, a minute after Unlock</span>
              </dd>
            </div>
          )}
          {!counting && lessProtected !== undefined && (
            <div className="facts-row">
              <dt>Repair</dt>
              <dd>
                {lessProtected === 0 ? "All kept as chosen" : `${lessProtected.toLocaleString()} ${lessProtected === 1 ? "Version" : "Versions"} less protected`}
              </dd>
            </div>
          )}
          {archive && archived && <HeldRow label={`Archived on ${accountLabel(archive)}`} held={archived} />}
          {archive && cold && (coldMonths > 0 || cold.files > 0) && <HeldRow label={`Cold on ${accountLabel(archive)}`} held={cold} />}
          {archive && mirrored && <HeldRow label={`Mirror on ${accountLabel(archive)}`} held={mirrored} />}
          {counting && (
            <div className="facts-row">
              <dt>Stored</dt>
              <dd>Counting…</dd>
            </div>
          )}
          {!counting && accounts.some((account) => account.used !== undefined) && (
            <div className="facts-row">
              <dt>Stored</dt>
              <dd>
                {filesBytes !== undefined && <span className="figure">{size(filesBytes)} of files · </span>}
                <span className="figure">{size(live.reduce((total, account) => total + (account.used ?? 0), 0))}</span>
                <span className="quiet"> on {live.length === 1 ? "1 account" : `${live.length} accounts`}</span>
              </dd>
            </div>
          )}
          <dt>Archive account</dt>
          <dd>{archive ? accountLabel(archive) : <span className="quiet">None</span>}</dd>
          {archive && (
            <div className="facts-row">
              <dt>Cold tier</dt>
              <dd>{coldMonths > 0 ? `Files unopened for ${coldMonths} months` : <span className="quiet">Off</span>}</dd>
            </div>
          )}
          <dt>Protected room</dt>
          <dd>
            {protectedRoom > 0 ? (
              <span className="figure">{size(protectedRoom)}</span>
            ) : (
              <span className="quiet">
                None yet: {schemeName(scheme)} needs {scheme.data! + scheme.parity!} accounts with room
              </span>
            )}
          </dd>
        </dl>
      )}
      {removable.length > 0 && (
        <ul className="account-rows">
          {accounts.map((account) => {
            const name = accountLabel(account);
            const twin = sameLogin(accounts, account);
            const label = (
              <span>
                {name}
                {account.name && <span className="account-id">{account.id || "Telegram"}</span>}
              </span>
            );
            const facts = (
              <>
                {account.removed ? (
                  <span className="quiet">Removed</span>
                ) : account.draining && account.state === "ok" ? (
                  <>
                    Draining
                    {account.left !== undefined && <span className="quiet"> · {account.left === 0 ? "empty" : `${size(account.left)} left`}</span>}
                  </>
                ) : account.state === "ok" ? (
                  <>
                    {account.used !== undefined && <span className="figure">{size(account.used)} used · </span>}
                    <span className="figure">{(account.id === "" || account.type === "telegram") && !account.limit ? "unlimited" : `${size(account.room)} free`}</span>
                    {account.limit !== undefined && <span className="quiet"> · at most {size(account.limit)}</span>}
                  </>
                ) : account.state === "starting" ? (
                  <span className="quiet">Starting…</span>
                ) : account.state === "refused" ? (
                  <span className="error">{refusal(account)}</span>
                ) : <span className="error">{withCode(account.state.replace(/^error: /, ""))}</span>}
                {account.journal && <span className="quiet"> · Drive's Journal</span>}
                {account.archive && <span className="quiet"> · Archive</span>}
                {twin.length > 0 && <span className="error"> · Same {serviceOf(account.type)} account as {twin.join(", ")}</span>}
                {account.speed && <span className="quiet"><Speed rate={account.speed} before=" · " /></span>}
                {account.waits && <span className="quiet"> · {slowDowns(account.waits)}</span>}
              </>
            );
            return (
              <li key={account.id} className={account.state === "refused" && !account.removed ? "account-retrying" : undefined}>
                {account.removed ? (
                  <div className="account-row">
                    {label}
                    <span>
                      {facts}
                      {account.email && <span className="account-email">{breakAfterAt(account.email)}</span>}
                    </span>
                  </div>
                ) : (
                  <button className="account-row" onClick={() => setLimiting(account)} aria-label={`${name}: rename, or set how much Obsignet may use`}>
                    {label}
                    <span>
                      {facts}
                      {account.email && <span className="account-email">{breakAfterAt(account.email)}</span>}
                    </span>
                    <Icon name="chevron" size={20} />
                  </button>
                )}
                {account.state === "refused" && !account.removed && <TryNow session={session} account={account} />}
              </li>
            );
          })}
        </ul>
      )}
      <div className="stack">
        {addTypes.length > 0 && (
          <button className="button wide" onClick={() => setAdding("choose")}>
            Add account
          </button>
        )}
        {data && data.offered.length > 1 && (
          <button className="button wide" onClick={() => setChoosing(true)}>
            Change protection
          </button>
        )}
        {data && (data.convert || unconverted(data) > 0) && (
          <button className="button wide" onClick={() => setConverting(true)}>
            {data.convert ? "Stop converting" : "Convert stored files"}
          </button>
        )}
        {removable.length > 0 && (
          <button className="button wide" onClick={() => setOrdering(true)}>
            Order accounts
          </button>
        )}
        {removable.length > 0 && (
          <button className="button wide" onClick={() => setArchiving(true)}>
            Change archive account
          </button>
        )}
        {archive && (
          <button className="button wide" onClick={() => setCooling(true)}>
            Change cold tier
          </button>
        )}
        {removable.length > 0 && (
          <button className="button wide" onClick={() => setRemoving("list")}>
            Remove an account
          </button>
        )}
      </div>
      {removing === "list" && (
        <Sheet title="Remove an account" onClose={() => setRemoving(null)}>
          <p className="sheet-body">Obsignet stops using it for good and deletes what it keeps there, and its sign-in on the Gateway. An account can be removed once it's drained and empty, or at once while it's failing.</p>
          <div className="sheet-list">
            {live.map((account) => {
              const barred = removeBarred(account, moving);
              return barred ? (
                <Barred key={account.id} label={accountLabel(account)} reason={barred} danger />
              ) : (
                <button key={account.id} className="sheet-item danger" onClick={() => setRemoving(account)}>
                  {accountLabel(account)}
                </button>
              );
            })}
          </div>
        </Sheet>
      )}
      {removing && removing !== "list" && (removing.id === "" || removing.state !== "ok") && <RemoveByNameSheet session={session} account={removing} onClose={() => setRemoving(null)} />}
      {removing && removing !== "list" && removing.id !== "" && removing.state === "ok" && (
        <Confirm
          title={`Remove ${accountLabel(removing)}?`}
          body={`Nothing of yours is left on it. Obsignet deletes ${keptThere(removing)} and its sign-in on the Gateway, and stops using it; close the account whenever you like.`}
          action="Remove"
          working="Removing…"
          danger
          onConfirm={() => remove(removing)}
          onClose={() => setRemoving(null)}
        />
      )}
      {cooling && archive && <ColdTierSheet session={session} archive={accountLabel(archive)} months={coldMonths} onClose={() => setCooling(false)} />}
      {archiving && <ArchiveSheet session={session} accounts={live} mirrorArchive={mirrorArchive} onClose={() => setArchiving(false)} />}
      {limiting && <LimitSheet session={session} account={limiting} onClose={() => setLimiting(null)} />}
      {ordering && <OrderSheet session={session} accounts={accounts.filter(placeable)} onClose={() => setOrdering(false)} />}
      {adding === "choose" && (
        <Sheet title="Add account" onClose={() => setAdding(null)}>
          <div className="sheet-list">
            {addTypes.includes("drive") && (
              <button className="sheet-item" onClick={() => setAdding("drive")}>
                Google Drive
              </button>
            )}
            {addTypes.includes("koofr") && (
              <button className="sheet-item" onClick={() => setAdding("koofr")}>
                Koofr
              </button>
            )}
            {addTypes.includes("telegram") && (
              <button className="sheet-item" onClick={() => setAdding("telegram")}>
                Telegram
              </button>
            )}
          </div>
        </Sheet>
      )}
      {adding === "drive" && <AddGoogleSheet session={session} taken={accounts.map((account) => account.id)} onClose={() => setAdding(null)} />}
      {adding === "koofr" && <AddKoofrSheet session={session} taken={accounts.map((account) => account.id)} onClose={() => setAdding(null)} />}
      {adding === "telegram" && <AddTelegramSheet session={session} taken={accounts.map((account) => account.id)} onClose={() => setAdding(null)} />}
      {choosing && <ProtectionSheet session={session.in()} spaceKey="drive" title="Protection for the drive" space="the drive" onClose={() => setChoosing(false)} />}
      {converting && <ConvertSheet session={session.in()} spaceKey="drive" space="the drive" onClose={() => setConverting(false)} />}
    </>
  );
}

function refusal(account: Account): string {
  const minutes = Math.ceil(((account.retry_at ?? 0) - Date.now()) / 60_000);
  const when = minutes <= 0 ? "shortly" : minutes < 60 ? `in ${minutes}\u00a0min` : `in ${Math.round(minutes / 60)}\u00a0h`;
  return `${serviceOf(account.type)} refused the login${account.too_many ? " (too many tries)" : ""}. Trying again ${when}`;
}

function TryNow({ session, account }: { session: Session; account: Account }) {
  const retry = useRetryAccount(session, account.id);
  const notice = useNotice();
  return (
    <div className="account-action">
      <button className="link" aria-busy={retry.isPending} aria-label={`Try now to sign in to ${accountLabel(account)}`} onClick={() => retry.isPending || retry.mutate(undefined, { onError: (err) => notice({ text: explain(err) }) })}>
        {retry.isPending ? "Trying…" : "Try now"}
      </button>
    </div>
  );
}

const keptThere = (account: Account) => (account.id === "" || account.type === "telegram" ? "its channels" : "its Obsignet folder");

function removed(account: Account, unreached?: boolean): string {
  return unreached ? `${accountLabel(account)} removed. Couldn't reach it to delete ${keptThere(account)}.` : `${accountLabel(account)} removed`;
}

function removeBarred(account: Account, moving: boolean): string {
  if (account.journal) return "Keeps the drive's Journal. Stop keeping it here from its sheet first.";
  if (account.compartment_journal) return "Keeps a Compartment's Journal. Choose other accounts for that Compartment first.";
  if (account.id !== "" && account.state !== "ok") return "";
  if (!account.draining || account.left !== 0) return account.draining ? "Draining. It can be removed once it's empty." : "Drain it from its sheet first, and wait until it's empty.";
  return account.id === "" && moving ? "Still holds a Journal or files being moved. Wait until nothing is left to move." : "";
}

/** Removes Telegram, the drive's own, or an account that is failing, confirmed by typing its name, as Shred is (#545). */
function RemoveByNameSheet({ session, account, onClose }: { session: Session; account: Account; onClose: () => void }) {
  const [typed, setTyped] = useState("");
  const backend = useRemoveBackend(session);
  const other = useRemoveAccount(session);
  const telegram = account.id === "";
  const removing = telegram ? backend : other;
  const busy = removing.isPending || removing.isSuccess;
  const error = removing.error ? explain(removing.error) : "";
  const notice = useNotice();
  const name = accountLabel(account);

  function remove(event: React.FormEvent) {
    event.preventDefault();
    (telegram ? backend.mutateAsync(typed) : other.mutateAsync({ account: account.id, name: typed })).then(
      (answer) => (notice({ text: removed(account, answer.unreached) }), onClose()),
      () => undefined,
    );
  }

  return (
    <Sheet title={`Remove ${name}?`} onClose={onClose}>
      {telegram ? (
        <p className="sheet-body">
          Nothing of yours is left on it. Obsignet deletes its channels, the old Journal channel too, and forgets its login on the Gateway. The drive then runs
          on the other accounts alone.
        </p>
      ) : (
        <p className="sheet-body">
          It isn't answering, so Obsignet can't drain it or delete {keptThere(account)}. What it holds is rebuilt on your other accounts from their pieces, and
          files kept as one copy there are lost. Its sign-in on the Gateway is deleted.
        </p>
      )}
      <form className="name-form" onSubmit={remove}>
        <label htmlFor="remove-account-name">
          Type <b>{name}</b> to confirm
        </label>
        <input id="remove-account-name" value={typed} onChange={(event) => setTyped(event.target.value)} autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="remove-account-error" />
        {error && (
          <p id="remove-account-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button danger" disabled={busy || typed.normalize("NFC").toLowerCase() !== name.normalize("NFC").toLowerCase()}>
            {busy ? "Removing…" : "Remove"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function OrderSheet({ session, accounts, onClose }: { session: Session; accounts: Account[]; onClose: () => void }) {
  const [ids, setIds] = useState(() => accounts.map((account) => account.id));
  const saving = useSetAccountOrder(session);
  const notice = useNotice();
  const busy = saving.isPending || saving.isSuccess;
  const byId = new Map(accounts.map((account) => [account.id, account]));
  const save = () =>
    saving.mutateAsync(ids).then(
      () => (notice({ text: "Order saved. New files follow it." }), onClose()),
      (err) => notice({ text: explain(err) }),
    );
  return (
    <Sheet title="Order accounts" onClose={onClose}>
      <p className="sheet-body quiet">New files go to the highest accounts that have room, one piece each. Files already stored stay where they are.</p>
      <ol className="sheet-list" aria-label="Accounts, highest first">
        {ids.flatMap((id) => byId.get(id) ?? []).map((account, i) => {
          const name = accountLabel(account);
          return (
            <li key={account.id} className="sheet-item order-row">
              <span className="sheet-text">
                {name}
                <span className="sheet-reason">{account.room >= 2 ** 50 ? "Unlimited" : `${size(account.room)} free`}</span>
              </span>
              <button className="icon-button" aria-label={`Move ${name} up`} aria-disabled={busy || i === 0} onClick={() => !busy && setIds(movedBy(ids, i, -1))}>
                <Icon name="up" size={20} />
              </button>
              <button className="icon-button" aria-label={`Move ${name} down`} aria-disabled={busy || i === ids.length - 1} onClick={() => !busy && setIds(movedBy(ids, i, 1))}>
                <Icon name="down" size={20} />
              </button>
            </li>
          );
        })}
      </ol>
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

function MirrorTargetSheet({ session, archive, toArchive, onClose }: { session: Session; archive: Account; toArchive: boolean; onClose: () => void }) {
  const set = useSetMirrorTarget(session);
  const notice = useNotice();
  const busy = set.isPending || set.isSuccess;
  const name = accountLabel(archive);
  const choose = (archived: boolean) =>
    archived === toArchive
      ? onClose()
      : set.mutateAsync(archived).then(
          () => (notice({ text: archived ? `The Mirror goes to ${name}` : "The Mirror goes to the bucket" }), onClose()),
          (err) => notice({ text: explain(err) }),
        );
  const item = (label: string, reason: string, archived: boolean) => (
    <button
      className="sheet-item"
      role="radio"
      aria-checked={archived === toArchive}
      aria-busy={busy && set.variables === archived}
      disabled={busy && set.variables !== archived}
      onClick={() => busy || choose(archived)}
    >
      <span className="sheet-text">
        {label}
        <span className="sheet-reason">{reason}</span>
      </span>
      {archived === toArchive && <Icon name="check" size={20} />}
    </button>
  );
  return (
    <Sheet title="Mirror to" onClose={onClose}>
      <p className="sheet-body quiet">The next pass copies the Mirrored Folders and the Journal there. The copies already on the other stay until you delete them.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Mirror to">
        {item("Bucket", "Named in config.json.", false)}
        {item(name, "The archive account, in Stores of its own.", true)}
      </div>
    </Sheet>
  );
}

function ArchiveSheet({ session, accounts, mirrorArchive, onClose }: { session: Session; accounts: Account[]; mirrorArchive: boolean; onClose: () => void }) {
  const set = useSetArchive(session);
  const notice = useNotice();
  const busy = set.isPending || set.isSuccess;
  const current = accounts.find((account) => account.archive);
  const [confirming, setConfirming] = useState<Account | null>(null);
  const choose = (account: Account | null) => {
    if (account === (current ?? null)) return onClose();
    if (account && account !== confirming) return setConfirming(account);
    return set.mutateAsync(account ? account.id : null).then(
      () => (notice({ text: account ? `${accountLabel(account)} is the archive account` : "No archive account" }), onClose()),
      (err) => notice({ text: explain(err) }),
    );
  };
  if (confirming) {
    const name = accountLabel(confirming);
    return (
      <Confirm
        title={`Make ${name} the archive account?`}
        body={`${name} then holds only archived copies. It takes nothing new, and the repair pass moves what Obsignet keeps there${confirming.used ? ` (${size(confirming.used)})` : ""} onto your other accounts, a batch at a time.`}
        action="Make archive"
        working="Saving…"
        onConfirm={() => choose(confirming)}
        onClose={() => setConfirming(null)}
      />
    );
  }
  const item = (label: string, reason: string, account: Account | null) => {
    const chosen = account === (current ?? null);
    const saving = busy && set.variables === (account ? account.id : null);
    return (
      <button key={account?.id ?? "none"} className="sheet-item" role="radio" aria-checked={chosen} aria-busy={saving} disabled={busy && !saving} onClick={() => busy || choose(account)}>
        <span className="sheet-text">
          {label}
          {reason && <span className="sheet-reason">{reason}</span>}
        </span>
        {chosen && <Icon name="check" size={20} />}
      </button>
    );
  };
  return (
    <Sheet title="Archive account" onClose={onClose}>
      <p className="sheet-body quiet">It holds only archived copies. New files go to the other accounts, and what it already holds moves to them in the background.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Archive account">
        {mirrorArchive && current ? <Barred label="None" reason="The Mirror goes here. Send it to the bucket first, under Mirror." /> : item("None", "Every account takes new files.", null)}
        {accounts.map((account) =>
          account.journal ? (
            <Barred key={account.id} label={accountLabel(account)} reason="Holds the Journal, so it can't be the archive." />
          ) : (
            item(accountLabel(account), "", account)
          ),
        )}
      </div>
    </Sheet>
  );
}

function ColdTierSheet({ session, archive, months, onClose }: { session: Session; archive: string; months: number; onClose: () => void }) {
  const set = useSetColdTier(session);
  const notice = useNotice();
  const [sending, setSending] = useState<string | null>(null);
  const [turningOff, setTurningOff] = useState(false);
  const send = (key: string, chosen: number, leave: boolean, done: string) => {
    setSending(key);
    set.mutateAsync({ months: chosen, leave }).then(
      () => (notice({ text: done }), onClose()),
      (err) => (setSending(null), notice({ text: explain(err) })),
    );
  };
  const choose = (chosen: number) => {
    if (chosen === months) return onClose();
    if (chosen === 0) return setTurningOff(true);
    send(String(chosen), chosen, false, `Files unopened for ${chosen} months go cold`);
  };
  const busy = sending !== null;
  const choice = (key: string, label: string, reason: string, onClick: () => void, checked?: boolean) => (
    <button key={key} className="sheet-item" role={checked === undefined ? undefined : "radio"} aria-checked={checked} aria-busy={sending === key} disabled={busy && sending !== key} onClick={busy ? undefined : onClick}>
      <span className="sheet-text">
        {label}
        <span className="sheet-reason">{reason}</span>
      </span>
      {checked && <Icon name="check" size={20} />}
    </button>
  );
  if (turningOff) {
    return (
      <Sheet title="Turn off the cold tier?" onClose={onClose}>
        <p className="sheet-body quiet">No more files will go cold. What about the ones already on {archive}?</p>
        <div className="sheet-list">
          {choice("back", "Move them back", "Onto your other accounts, kept as their folders say, in the background.", () => send("back", 0, false, "The cold tier is off; cold files are moving back"))}
          {choice("leave", "Leave them cold", `They stay on ${archive} until each is opened or gets a new Version.`, () => send("leave", 0, true, `The cold tier is off; cold files stay on ${archive}`))}
        </div>
        <div className="sheet-actions">
          <button className="button" onClick={onClose} disabled={busy}>
            Cancel
          </button>
        </div>
      </Sheet>
    );
  }
  const reasons: Record<number, string> = {
    0: "Every file stays on your accounts.",
    3: "The shortest wait. Frees the most room.",
    6: "A season unopened.",
    12: "Only what you haven't touched in a year.",
  };
  return (
    <Sheet title="Cold tier" onClose={onClose}>
      <p className="sheet-body quiet">A file nobody downloads or previews for that long goes cold: it moves to {archive} as a single copy, in the background, and its thumbnail stays. Opening it reads it from there, slower, and moves it back.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Cold tier">
        {[0, 3, 6, 12].map((each) => choice(String(each), each === 0 ? "Off" : `${each} months unopened`, reasons[each], () => choose(each), each === months))}
      </div>
    </Sheet>
  );
}

/** Names a new Google Drive account, then sends the browser to Google to sign in (#431); Google sends it back to the Gateway, which adds it. */
function AddGoogleSheet({ session, taken, onClose }: { session: Session; taken: string[]; onClose: () => void }) {
  const [id, setId] = useState(() => {
    let n = 1;
    while (taken.includes(`gdrive-${n}`)) n++;
    return `gdrive-${n}`;
  });
  const [error, setError] = useState("");
  const adding = useAddGoogle(session);
  const sending = adding.isPending || adding.isSuccess;
  const valid = /^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/.test(id);
  const start = (event: React.FormEvent) => {
    event.preventDefault();
    if (!valid) return setError("Use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit.");
    setError("");
    adding.mutateAsync(id).then(
      (url) => location.assign(url),
      (err) => {
        const status = (err as { status?: number }).status;
        setError(status === 409 ? `${id} is taken: an account ID is never used twice. Choose another.` : explain(err));
      },
    );
  };
  return (
    <Sheet title="Add Google Drive" onClose={onClose}>
      <form className="name-form" onSubmit={start}>
        <label htmlFor="account-id">Account ID</label>
        <input id="account-id" value={id} onChange={(event) => (setId(event.target.value.trim()), setError(""))} autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="account-id-note account-id-error" />
        <p id="account-id-note" className="quiet">
          Names this account here and its folder in Google Drive. It can't be changed later. Next, Google asks you to sign in and allow Obsignet to keep files there.
        </p>
        {error && (
          <p id="account-id-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={sending || !id}>
            {sending ? "Opening Google…" : "Sign in to Google"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function AddKoofrSheet({ session, taken, onClose }: { session: Session; taken: string[]; onClose: () => void }) {
  const [id, setId] = useState(() => {
    let n = 1;
    while (taken.includes(`koofr-${n}`)) n++;
    return `koofr-${n}`;
  });
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const adding = useAddKoofr(session);
  const valid = /^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/.test(id);
  const add = (event: React.FormEvent) => {
    event.preventDefault();
    if (!valid) return setError("Use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit.");
    setError("");
    adding.mutateAsync({ id, email: email.trim(), password }).then(onClose, (err) => {
      const status = err instanceof GatewayError ? err.status : 0;
      const message = err instanceof GatewayError ? err.message : "";
      setError(
        status === 422
          ? "Koofr didn't accept this email and app password. Check both, or make a new app password. Nothing was saved."
          : status === 409 && message.includes("already added")
            ? `${message.charAt(0).toUpperCase()}${message.slice(1).trim()}. Each Koofr login can be added once.`
            : status === 409
              ? `${id} is taken: an account ID is never used twice. Choose another.`
              : explain(err),
      );
    });
  };
  const edit = (set: (value: string) => void) => (event: React.ChangeEvent<HTMLInputElement>) => (set(event.target.value), setError(""));
  return (
    <Sheet title="Add Koofr" onClose={onClose}>
      <form className="name-form" onSubmit={add}>
        <label htmlFor="account-id">Account ID</label>
        <input id="account-id" value={id} onChange={edit((value) => setId(value.trim()))} autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="account-id-note" />
        <p id="account-id-note" className="quiet">
          Names this account here and its folder in Koofr. It can't be changed later.
        </p>
        <label htmlFor="koofr-email">Koofr email</label>
        <input id="koofr-email" type="email" inputMode="email" value={email} onChange={edit(setEmail)} autoComplete="off" autoCapitalize="none" spellCheck={false} />
        <label htmlFor="koofr-password">App password</label>
        <input id="koofr-password" type="password" value={password} onChange={edit(setPassword)} autoComplete="new-password" aria-describedby="koofr-password-note koofr-error" />
        <p id="koofr-password-note" className="quiet">
          Make an app password in Koofr under Preferences → Password → App passwords.
        </p>
        {error && (
          <p id="koofr-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={adding.isPending || !id || !email.trim() || !password}>
            {adding.isPending ? "Checking…" : "Check and add"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** Sets the most Obsignet uses of an account, recorded in the drive's Journal (#443): at the limit it takes no new pieces. */
function LimitSheet({ session, account, onClose }: { session: Session; account: Account; onClose: () => void }) {
  const notice = useNotice();
  const [gb, setGb] = useState(account.limit ? String(+(account.limit / 2 ** 30).toFixed(1)) : "");
  const [error, setError] = useState("");
  const limiting = useSetLimit(session, account.id);
  const sending = limiting.isPending || limiting.isSuccess;
  const drainer = useSetDraining(session, account.id);
  const telegram = account.id === "";
  const name = accountLabel(account);
  const [renaming, setRenaming] = useState(false);
  const [changing, setChanging] = useState(false);
  const [draining, setDraining] = useState(false);
  const [unkeeping, setUnkeeping] = useState(false);
  const drain = (on: boolean) =>
    drainer.mutateAsync(on).then(() => {
      notice({ text: on ? `${name} is draining: nothing new goes there` : `${name} takes new pieces again` });
      onClose();
    });
  const send = (bytes: number) => {
    setError("");
    limiting.mutateAsync(bytes).then(
      () => {
        notice({ text: bytes ? `${name}: Obsignet uses at most ${size(bytes)}` : `${name}: no limit` });
        onClose();
      },
      (err) => setError(explain(err)),
    );
  };
  const save = (event: React.FormEvent) => {
    event.preventDefault();
    const n = Number(gb.replace(",", "."));
    if (!gb.trim() || !Number.isFinite(n) || n <= 0) return setError("Enter a size in GB above 0, or choose No limit.");
    send(Math.round(n * 2 ** 30));
  };
  if (renaming) return <RenameAccount session={session} account={account} onClose={onClose} />;
  if (changing) return <ChangePassword session={session} account={account} onClose={onClose} />;
  if (unkeeping) return <StopJournal session={session} account={account} name={name} onClose={() => setUnkeeping(false)} onDone={onClose} />;
  if (draining)
    return (
      <Confirm
        title={`Drain ${name}?`}
        body={`${name} takes nothing new, and the repair pass moves what Obsignet keeps there${account.used ? ` (${size(account.used)})` : ""} onto your other accounts, a batch at a time. It stays connected${telegram ? ", and a Compartment's Journal kept on Telegram stays there for now" : ""}. Once it's empty, you can remove it.`}
        action="Drain"
        working="Draining…"
        onConfirm={() => drain(true).catch((err) => notice({ text: explain(err) }))}
        onClose={() => setDraining(false)}
      />
    );
  return (
    <Sheet title={name} onClose={onClose}>
      {(account.name || account.email) && (
        <p className="sheet-body quiet">
          {account.name && <>Storage Account {account.id || "Telegram"}. </>}
          {account.email && <>The {serviceOf(account.type)} account {account.email}</>}
        </p>
      )}
      <div className="sheet-list">
        <button className="sheet-item" onClick={() => setRenaming(true)}>
          <Icon name="rename" />
          Rename
        </button>
        {account.type === "koofr" && (
          <button className="sheet-item" onClick={() => setChanging(true)}>
            <Icon name="lock" />
            Change app password
          </button>
        )}
        {account.draining ? (
            <button className="sheet-item" aria-busy={drainer.isPending} onClick={() => drainer.isPending || drain(false).catch((err) => setError(explain(err)))}>
              <Icon name="upload" />
              {drainer.isPending ? "Stopping…" : "Stop draining"}
            </button>
          ) : (
            <button className="sheet-item" onClick={() => setDraining(true)}>
              <Icon name="download" />
              Drain {name}
            </button>
          )}
        {account.state === "ok" && <SpeedItem session={session} account={account.id} />}
        <JournalItem session={session} account={account} name={name} onStop={() => setUnkeeping(true)} onClose={onClose} />
      </div>
      <form className="name-form" onSubmit={save}>
        <label htmlFor="account-limit">Use at most (GB)</label>
        <input id="account-limit" inputMode="decimal" value={gb} onChange={(event) => (setGb(event.target.value), setError(""))} autoFocus autoComplete="off" placeholder="No limit" aria-describedby="account-limit-note account-limit-error" />
        <p id="account-limit-note" className="quiet">
          {account.used !== undefined ? `Obsignet keeps ${size(account.used)} here now. ` : ""}{telegram
            ? "At the limit, Telegram takes nothing new: new files go only to the other accounts, and wait to be stored if they're full too. Files still to move count."
            : "At the limit, new files go to the other accounts; nothing already here moves."}
        </p>
        {error && (
          <p id="account-limit-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          {account.limit ? (
            <button type="button" className="button" disabled={sending} onClick={() => send(0)}>
              No limit
            </button>
          ) : (
            <button type="button" className="button" onClick={onClose}>
              Cancel
            </button>
          )}
          <button className="button primary" disabled={sending} aria-busy={sending}>
            {sending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** An email that may wrap only after its @, never inside the name or domain (#452). */
function breakAfterAt(email: string) {
  const at = email.indexOf("@");
  return at < 0 ? (
    email
  ) : (
    <>
      {email.slice(0, at + 1)}
      <wbr />
      {email.slice(at + 1)}
    </>
  );
}

/** Text with each `command` in it set as code, as the Gateway's errors quote them. */
function withCode(text: string) {
  return text.split(/`([^`]+)`/).map((part, i) => (i % 2 ? <code key={i}>{part}</code> : part));
}

/** Staging's row: the files not Stored yet and the disk they hold (#342). */
function staged({ files, bytes, cap }: { files: number; bytes: number; cap: number }): string {
  if (files === 0 && bytes === 0) return "All stored";
  // In the GB of staging_cap_gb, 2^30 bytes each, so the cap reads as configured.
  const gb = (n: number) => (n / 2 ** 30).toLocaleString(undefined, { maximumFractionDigits: 1 });
  const what = files === 0 ? "Uploads arriving" : `${files.toLocaleString()} ${files === 1 ? "file" : "files"} waiting`; // bytes held only by uploads in progress
  return `${what}, ${gb(bytes)} of ${gb(cap)} GB`;
}

function SavingChanges({ staging }: { staging: NonNullable<GatewayStatus["staging"]> }) {
  if (staging.stopped) {
    const why = staging.stopped === "second_writer" ? "another Gateway wrote to the Journal" : "some no longer fit the Journal and were set aside on the Gateway";
    return <span className="error" role="alert"> · Changes stopped: {why}. Lock and Unlock.</span>;
  }
  if (!staging.saving) return null;
  const minutes = Math.floor(staging.saving.seconds / 60);
  if (minutes >= 10) return <span className="warning"> · Changes not saved to the accounts for {minutes.toLocaleString()} min</span>;
  return <span className="quiet"> · Saving changes…</span>;
}

function allFull(accounts: Account[]): boolean {
  const taking = accounts.filter((account) => placeable(account) && !account.draining && account.state === "ok");
  return taking.length > 0 && taking.every((account) => account.room === 0);
}

/** An account's slow-downs since Unlock, in words (#474). */
function slowDowns({ count, last_seconds, at }: { count: number; last_seconds: number; at: number }): string {
  const when = new Date(at).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
  const times = count === 1 ? "once" : `${count.toLocaleString()} times`;
  return `slowed down ${times}, last at ${when}${last_seconds > 0 ? ` for ${last_seconds.toLocaleString()} s` : ""}`;
}

/**
 * Renames an account (#457): only what it shows as. Its ID stays, and an
 * empty name shows the ID again.
 */
function ChangePassword({ session, account, onClose }: { session: Session; account: Account; onClose: () => void }) {
  const notice = useNotice();
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const changing = useChangeAccountPassword(session, account.id);
  const sending = changing.isPending || changing.isSuccess;
  const name = accountLabel(account);
  const change = (event: React.FormEvent) => {
    event.preventDefault();
    setError("");
    changing.mutateAsync(password).then(
      () => {
        notice({ text: `${name} signs in with its new app password` });
        onClose();
      },
      (err) => {
        const status = err instanceof GatewayError ? err.status : 0;
        setError(
          status === 422
            ? "Koofr didn't accept this app password. Check it, or make a new one. Nothing was saved."
            : status === 429
              ? "Koofr says it was tried too often. Try again later. Nothing was saved."
              : explain(err),
        );
      },
    );
  };
  return (
    <Sheet title={`Change app password for ${name}`} onClose={onClose}>
      <form className="name-form" onSubmit={change}>
        <label htmlFor="koofr-new-password">New app password</label>
        <input id="koofr-new-password" type="password" value={password} onChange={(event) => (setPassword(event.target.value), setError(""))} autoFocus autoComplete="new-password" aria-describedby="koofr-new-password-note koofr-new-password-error" />
        <p id="koofr-new-password-note" className="quiet">
          Make an app password in Koofr under Preferences → Password → App passwords{account.email ? ` for ${account.email}` : ""}.
        </p>
        {error && (
          <p id="koofr-new-password-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={sending || !password} aria-busy={sending}>
            {sending ? "Checking…" : "Check and save"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function RenameAccount({ session, account, onClose }: { session: Session; account: Account; onClose: () => void }) {
  const notice = useNotice();
  const id = account.id || "Telegram";
  const [name, setName] = useState(account.name ?? "");
  const [error, setError] = useState("");
  const renaming = useRenameAccount(session, account.id);
  const sending = renaming.isPending || renaming.isSuccess;
  const send = (to: string) => {
    setError("");
    renaming.mutateAsync(to).then(
      () => {
        notice({ text: to ? `${id} is now ${to}` : `${id} shows as its ID again` });
        onClose();
      },
      (err) => setError(explain(err)),
    );
  };
  return (
    <Sheet title={`Rename ${accountLabel(account)}`} onClose={onClose}>
      <form className="name-form" onSubmit={(event) => (event.preventDefault(), send(name.trim()))}>
        <label htmlFor="account-name">Name</label>
        <input id="account-name" value={name} maxLength={64} onChange={(event) => (setName(event.target.value), setError(""))} autoFocus autoComplete="off" placeholder={id} aria-describedby="account-name-note account-name-error" />
        <p id="account-name-note" className="quiet">
          Only what it shows as. It stays {id} underneath, so nothing stored changes.
        </p>
        {error && (
          <p id="account-name-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          {account.name ? (
            <button type="button" className="button" disabled={sending} onClick={() => send("")}>
              Use {id}
            </button>
          ) : (
            <button type="button" className="button" onClick={onClose}>
              Cancel
            </button>
          )}
          <button className="button primary" disabled={sending} aria-busy={sending}>
            {sending ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
