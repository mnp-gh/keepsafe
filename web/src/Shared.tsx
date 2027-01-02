// The Shared tab: Compartments (ADR-0010), each opened like a folder, and
// the sheets that share, hand over and Shred one.
import { Fragment, useState } from "react";
import { GatewayError, sameScheme, schemeName, spaceUse, spread, survivesNow, namesOf, survives, unconverted, type Compartment, type Scheme, type Session } from "./gateway";
import {
  useAddGuest,
  useAllCompartments,
  useAsking,
  useCloseSecure,
  useMakeCompartment,
  useMirrorCompartment,
  useProtection,
  useRefreshStatus,
  useRenameCompartment,
  useSetAccounts,
  useSetAsking,
  useSetScheme,
  useShredCompartment,
  useStatus,
} from "./queries";
import { MakePhraseC, OpenSecure, phraseCFirst } from "./Secure";
import { useFlip } from "./useFlip";
import { WhereSheet, whereAccounts } from "./WhereSheet";
import { Confirm, Icon, Sheet, explain, formatSize, formatStorage, useNotice, type IconName } from "./ui";

/** Names are compared as the Gateway compares file names: NFC, case-folded. */
const same = (a: string, b: string) => a.normalize("NFC").toLowerCase() === b.normalize("NFC").toLowerCase();

export const sameEmail = (a?: string, b?: string) => !!a && !!b && a.toLowerCase() === b.toLowerCase();

/** The Compartments, as rows that open like folders; closed secure ones as one row that asks for phrase C. */
export function SharedList({ session, onOpen }: { session: Session; onOpen: (compartment: Compartment) => void }) {
  const all = useAllCompartments(session);
  const list = { ...all, data: all.data?.filter((each) => !each.closed) };
  const closed = all.data?.filter((each) => each.closed).length ?? 0;
  const owner = session.role === "owner";
  const gateway = useStatus({ enabled: owner });
  const [opening, setOpening] = useState(false);
  const close = useCloseSecure(session);
  const closing = close.isPending;
  const notice = useNotice();

  const closeSecure = () =>
    close.mutateAsync().then(
      () => notice({ text: "Secure Compartments closed. Phrase C opens them again." }),
      (err) => notice({ text: explain(err) }),
    );

  return (
    <>
      <h1 className="section">
        Shared
        {all.data && <span className="number">{all.data.length}</span>}
      </h1>
      {owner && gateway.data?.secure === "open" && list.data?.some((each) => each.secure) && (
        <div className="list-action">
          <button className="link" disabled={closing} onClick={closeSecure}>
            <Icon name="lock" size={16} />
            {closing ? "Closing…" : "Close secure"}
          </button>
        </div>
      )}
      {list.isPending && (
        <ul className="rows" aria-busy="true" aria-label="Loading">
          {[0, 1].map((i) => (
            <li key={i} className="row skeleton" />
          ))}
        </ul>
      )}
      {list.isError && (
        <p className="error" role="alert">
          {explain(list.error)}{" "}
          <button className="link" onClick={() => list.refetch()}>
            Try again
          </button>
        </p>
      )}
      {all.data?.length === 0 && (
        <p className="quiet empty">
          {owner
            ? "Nothing shared yet. Make a Compartment with the + button, then share it with a Guest from its ⋯ menu."
            : "Nothing is shared with you yet."}
        </p>
      )}
      {!!all.data?.length && (
        <ul className="rows">
          {closed > 0 && (
            <li className="row">
              <button className="row-main" onClick={() => setOpening(true)}>
                <Icon name="lock" />
                <span className="row-text">
                  <span className="row-name">
                    <span className="number">{closed}</span> secure Compartment{closed === 1 ? "" : "s"}
                  </span>
                  <span className="row-meta">Closed · type phrase C to open</span>
                </span>
              </button>
            </li>
          )}
          {(list.data ?? []).map((compartment) => (
            <li key={compartment.id} className="row">
              <button className="row-main" onClick={() => onOpen(compartment)}>
                <Icon name="compartment" />
                <span className="row-text">
                  <span className="row-name">{compartment.name}</span>
                  <span className="row-meta">
                    {compartment.secure && <Icon name="lock" size={16} />}
                    {[compartment.secure ? "Secure Compartment" : "Compartment", compartment.size > 0 && formatSize(compartment.size)].filter(Boolean).join(" · ")}
                  </span>
                </span>
                <SharingWord compartment={compartment} viewer={session.identity} />
              </button>
              <CompartmentActions session={session} compartment={compartment} />
            </li>
          ))}
        </ul>
      )}
      {opening && <OpenSecure session={session} onClose={() => setOpening(false)} onOpened={() => (setOpening(false), notice({ text: "Secure Compartments open until you close them or Lock." }))} />}
    </>
  );
}

/** Who a Compartment is shared with, as printed words: never a pill. */
function SharingWord({ compartment, viewer }: { compartment: Compartment; viewer: string }) {
  return (
    <span className="sharing">
      {compartment.guests.length ? (
        <>
          Shared with <span className="number">{compartment.guests.length}</span>
        </>
      ) : (
        "Only you"
      )}
    </span>
  );
}

/** How uploads in a space ask for a File Password, and a toggle for the Owner. */
export function useAskingToggle(session: Session, spaceKey: string, enabled = true) {
  const query = useAsking(session, spaceKey, enabled);
  const set = useSetAsking(session, spaceKey);
  const flip = useFlip(query.data !== "optional", (on) => set.mutateAsync(on ? "always" : "optional"));
  return { always: flip.on, pending: flip.pending, ready: query.isSuccess, toggle: flip.flip };
}

/** The setting as a two-line sheet item or switch row. */
export function AskingToggle({ session, spaceKey }: { session: Session; spaceKey: string }) {
  const { always, pending, ready, toggle } = useAskingToggle(session, spaceKey);
  return (
    <button className="sheet-item two-line" role="switch" aria-checked={always} aria-busy={pending} disabled={!ready} onClick={toggle}>
      Ask for a File Password on every upload
      <span className="sheet-reason">{always ? "On: skipping it takes a second tap." : "Off: a File Password is offered."}</span>
    </button>
  );
}

/** The protection as a two-line sheet item, where there is a choice to make. */
function ProtectionItem({ session, spaceKey, onOpen }: { session: Session; spaceKey: string; onOpen: () => void }) {
  const { data } = useProtection(session, spaceKey);
  if (!data || data.offered.length === 0) return null;
  return (
    <button className="sheet-item two-line" onClick={onOpen}>
      Protection
      <span className="sheet-reason">
        {schemeName(data.scheme)}: {survives(data.scheme).toLowerCase()}.
      </span>
    </button>
  );
}

/** Choosing how new files in a space are kept (#362), and whether those already stored are converted to it (#626). */
export function ProtectionSheet({ session, spaceKey, title, space, onClose }: { session: Session; spaceKey: string; title: string; space: string; onClose: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const [chosen, setChosen] = useState<Scheme | null>(null);
  const [converting, setConverting] = useState(false);
  const choose = (scheme: Scheme) => (!data || sameScheme(scheme, data.scheme) ? onClose() : setChosen(scheme));
  if (chosen && data) return <ChangeSheet session={session} spaceKey={spaceKey} space={space} to={chosen} onClose={() => setChosen(null)} onDone={onClose} />;
  if (converting) return <ConvertSheet session={session} spaceKey={spaceKey} space={space} onClose={onClose} />;
  return (
    <Sheet title={title} onClose={onClose}>
      <p className="sheet-body quiet">For new files. You choose what happens to the files already stored.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Protection">
        {data?.offered.map((scheme) => {
          const current = sameScheme(scheme, data.scheme);
          return (
            <button key={schemeName(scheme)} className="sheet-item" role="radio" aria-checked={current} onClick={() => choose(scheme)}>
              <span className="sheet-text">
                {schemeName(scheme)}
                <span className="sheet-reason">
                  {survivesNow(scheme, data.places)} · {spaceUse(scheme)}
                </span>
              </span>
              {current && <Icon name="check" size={20} />}
            </button>
          );
        })}
      </div>
      {data && (data.convert || unconverted(data) > 0) && (
        <div className="sheet-list">
          <button className="sheet-item two-line" onClick={() => setConverting(true)}>
            {data.convert ? "Stop converting" : "Convert stored files"}
            <span className="sheet-reason">{formatStorage(unconverted(data))} isn't kept as {schemeName(data.scheme)} yet.</span>
          </button>
        </div>
      )}
    </Sheet>
  );
}

function ChangeSheet({ session, spaceKey, space, to, onClose, onDone }: { session: Session; spaceKey: string; space: string; to: Scheme; onClose: () => void; onDone: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const set = useSetScheme(session, spaceKey);
  const notice = useNotice();
  const busy = set.isPending || set.isSuccess;
  if (!data) return null;
  const now = to.copies ? null : spread(to, data.places);
  const bytes = unconverted({ ...data, scheme: to });
  const change = (convert: boolean) =>
    set.mutateAsync({ to, convert }).then(
      () => (notice({ text: convert ? `Changed to ${schemeName(to)}; stored files are converting` : `Changed to ${schemeName(to)} for new files` }), onDone()),
      (err) => notice({ text: explain(err) }),
    );
  const body = (
    <>
      New files in {space} will be kept as {schemeName(to)}: {survivesNow(to, data.places).toLowerCase()}, and each takes {spaceUse(to).replace(" the space", "")} its size.
      {now && now.short > 0 && !now.copies && ` Some accounts hold more than one piece until then, so those files count as less protected.`}
    </>
  );
  if (bytes === 0) return <Confirm title={`Change to ${schemeName(to)}?`} body={body} action="Change" working="Changing…" onConfirm={() => change(false)} onClose={onClose} />;
  const choices = [
    { convert: false, label: "New files only", reason: `Stored files keep the protection they have.${data.scheme.copies ? " They count as less protected until converted." : ""}` },
    { convert: true, label: "Convert stored files too", reason: converts(to, bytes) },
  ];
  return (
    <Sheet title={`Change to ${schemeName(to)}?`} onClose={onClose}>
      <p className="sheet-body">{body} What about the files already stored?</p>
      <div className="sheet-list">
        {choices.map((choice) => (
          <button key={choice.label} className="sheet-item two-line" disabled={busy} aria-busy={busy && set.variables?.convert === choice.convert} onClick={() => change(choice.convert)}>
            {choice.label}
            <span className="sheet-reason">{choice.reason}</span>
          </button>
        ))}
      </div>
      <div className="sheet-actions">
        <button className="button" onClick={onClose} disabled={busy}>
          Cancel
        </button>
      </div>
    </Sheet>
  );
}

const converts = (to: Scheme, bytes: number) =>
  `${formatStorage(bytes)} is read and uploaded again in the background. Folders with their own choice and archived files stay as they are.${to.copies ? " These files lose protection: losing the account that holds one loses it." : ""}`;

/** Converts a space's stored files to its protection, or stops converting them (#626). */
export function ConvertSheet({ session, spaceKey, space, onClose }: { session: Session; spaceKey: string; space: string; onClose: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const set = useSetScheme(session, spaceKey);
  const notice = useNotice();
  const [stopping] = useState(!!data?.convert);
  if (!data) return null;
  const name = schemeName(data.scheme);
  const run = (convert: boolean, done: string) =>
    set.mutateAsync({ to: data.scheme, convert }).then(
      () => notice({ text: done }),
      (err) => notice({ text: explain(err) }),
    );
  if (stopping)
    return <Confirm title="Stop converting?" body={`Files in ${space} already converted stay ${name}. The rest keep the protection they have, and you can convert them later.`} action="Stop" working="Stopping…" onConfirm={() => run(false, "Stopped converting")} onClose={onClose} />;
  return <Confirm title={`Convert stored files to ${name}?`} body={`In ${space}, ${converts(data.scheme, unconverted(data))}`} action="Convert" working="Starting…" danger={!!data.scheme.copies} onConfirm={() => run(true, `Converting stored files to ${name}`)} onClose={onClose} />;
}

/** Where a Compartment's files go, as a two-line sheet item, where it can choose (#424, #573). */
function WhereItem({ session, spaceKey, onOpen }: { session: Session; spaceKey: string; onOpen: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const names = namesOf(useStatus().data?.accounts);
  if (!data?.accounts) return null;
  const on = data.accounts.length === 0 ? "Every Storage Account" : data.accounts.map(names).join(", ");
  return (
    <button className="sheet-item two-line" onClick={onOpen}>
      Goes to
      <span className="sheet-reason">{data.scheme.copies && data.where === "spread" ? `Spread evenly over ${data.accounts.length === 0 ? "every Storage Account" : on}` : on}</span>
    </button>
  );
}

/** Choosing the only accounts a Compartment keeps its files on (#424, #573): none or every one checked means every one, added later too; a One copy Compartment also chooses how its files go among them. */
function CompartmentWhere({ session, spaceKey, title, onClose }: { session: Session; spaceKey: string; title: string; onClose: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const gateway = useStatus();
  const set = useSetAccounts(session, spaceKey);
  const notice = useNotice();
  if (!data?.accounts || !gateway.data) return null;
  const checked = data.accounts;
  return (
    <WhereSheet
      title={title}
      about="New files go only to the accounts checked, and files already elsewhere move onto them in the background. None checked means every account, added later too."
      accounts={whereAccounts(gateway.data.accounts ?? [], checked)}
      checked={checked}
      rule={data.scheme.copies ? (data.where ?? "order") : undefined}
      everyAsNone
      scheme={data.scheme}
      save={(accounts, where) => set.mutateAsync({ accounts, where: data.scheme.copies ? where : undefined }).then(() => notice({ text: "Accounts saved. Files elsewhere move in the background." }))}
      onClose={onClose}
    />
  );
}

/** A sheet item the viewer may not use: shown, dimmed, with the reason. */
export function Barred({ label, reason, danger, icon }: { label: string; reason: string; danger?: boolean; icon?: IconName }) {
  return (
    <button className={danger ? "sheet-item danger" : "sheet-item"} aria-disabled="true">
      {icon && <Icon name={icon} size={20} />}
      <span className="sheet-text">
        {label}
        <span className="sheet-reason">{reason}</span>
      </span>
    </button>
  );
}

function MirrorSwitch({ session, compartment }: { session: Session; compartment: Compartment }) {
  const mirror = useFlip(!!compartment.mirrored, useMirrorCompartment(session, compartment).mutateAsync);
  return (
    <button className="sheet-item two-line" role="switch" aria-checked={mirror.on} aria-busy={mirror.pending} onClick={mirror.flip}>
      Mirror all of it
      <span className="sheet-reason">{mirror.on ? "On: losing a Storage Account doesn't lose it." : "Off: only its Mirrored folders are copied."}</span>
    </button>
  );
}

function CompartmentActions({ session, compartment }: { session: Session; compartment: Compartment }) {
  const [sheet, setSheet] = useState<"menu" | "guests" | "shred" | "details" | "rename" | "protection" | "where" | null>(null);
  const close = () => setSheet(null);
  const owner = session.role === "owner";
  return (
    <>
      <button className="row-more" aria-label={`Actions for ${compartment.name}`} onClick={() => setSheet("menu")}>
        <Icon name="more" />
      </button>
      {sheet === "menu" && (
        <Sheet title={compartment.name} onClose={close}>
          <div className="sheet-list">
            <button className="sheet-item" onClick={() => setSheet("guests")}>
              Guests
            </button>
            {owner && (
              <button className="sheet-item" onClick={() => setSheet("rename")}>
                Rename
              </button>
            )}
            {owner && <AskingToggle session={session.in(compartment.id)} spaceKey={compartment.id} />}
            {owner && <ProtectionItem session={session.in(compartment.id)} spaceKey={compartment.id} onOpen={() => setSheet("protection")} />}
            {owner && <WhereItem session={session.in(compartment.id)} spaceKey={compartment.id} onOpen={() => setSheet("where")} />}
            {owner && <MirrorSwitch session={session} compartment={compartment} />}
            {owner && compartment.stores && (
              <button className="sheet-item" onClick={() => setSheet("details")}>
                More details
              </button>
            )}
            {owner ? (
              <button className="sheet-item danger" onClick={() => setSheet("shred")}>
                Shred
              </button>
            ) : (
              <Barred label="Shred" reason="Only the Owner can Shred this." danger />
            )}
          </div>
        </Sheet>
      )}
      {sheet === "guests" && <GuestsSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "protection" && <ProtectionSheet session={session.in(compartment.id)} spaceKey={compartment.id} title={`Protection for ${compartment.name}`} space={compartment.name} onClose={close} />}
      {sheet === "where" && <CompartmentWhere session={session.in(compartment.id)} spaceKey={compartment.id} title={`Where ${compartment.name}'s files go`} onClose={close} />}
      {sheet === "shred" && <ShredSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "details" && <DetailsSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "rename" && <RenameSheet session={session} compartment={compartment} onClose={close} />}
    </>
  );
}

/** Where the Compartment lives in the Storage Backend, for the Owner. */
/** Where a Journal Store on the accounts is kept (#424): one account or two, or one and Telegram. */
const journalOn = (on: string[] | undefined, names: (id: string) => string) => (on?.length ? `On ${on.map(names).join(" and ")}` : "On both Journal Accounts");

function DetailsSheet({ session, compartment: listed, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const compartment = useAllCompartments(session).data?.find((each) => each.id === listed.id) ?? listed;
  const stores = compartment.stores ?? [];
  const legacy = stores.some((store) => store.role === "content" && store.title === compartment.name);
  const gateway = useStatus();
  const names = namesOf(gateway.data?.accounts);
  return (
    <Sheet title={compartment.name} onClose={onClose}>
      <p className="sheet-body quiet">
        {legacy
          ? "Made before names were sealed: the Storage Backend sees this Compartment's name as its title."
          : "The Storage Backend sees only these titles. The name is sealed under your Recovery Phrase."}
      </p>
      <dl className="facts">
        {compartment.on_accounts && <StoredFacts session={session} compartment={compartment} names={names} />}
        {stores.map((store) => (
          <Fragment key={store.id}>
            <dt>{store.role === "content" ? "Content Store" : "Journal Store"}</dt>
            <dd>
              <code>{store.title}</code>
              <span className="row-meta">{store.id ? `ID ${store.id}` : journalOn(store.on, names)}</span>
            </dd>
          </Fragment>
        ))}
      </dl>
    </Sheet>
  );
}

function StoredFacts({ session, compartment, names }: { session: Session; compartment: Compartment; names: (id: string) => string }) {
  const { data } = useProtection(session.in(compartment.id), compartment.id);
  const held = compartment.held && Object.entries(compartment.held).sort(([a, x], [b, y]) => y - x || a.localeCompare(b));
  return (
    <>
      {data && (
        <div className="facts-row">
          <dt>Protection</dt>
          <dd>
            {schemeName(data.scheme)} <span className="quiet">· {survivesNow(data.scheme, data.places).toLowerCase()}</span>
          </dd>
        </div>
      )}
      <div className="facts-row">
        <dt>Stored on</dt>
        {!held ? (
          <dd className="quiet">Counting…</dd>
        ) : held.length === 0 ? (
          <dd className="quiet">Nothing stored yet</dd>
        ) : (
          <dd>
            <ul className="stored-on">
              {held.map(([account, bytes]) => (
                <li key={account}>
                  {names(account)} <span className="figure quiet">{formatSize(bytes)}</span>
                </li>
              ))}
            </ul>
          </dd>
        )}
      </div>
    </>
  );
}

function GuestsSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [email, setEmail] = useState("");
  const adding = useAddGuest(session, compartment);
  const busy = adding.isPending;
  const error = adding.error ? (adding.error instanceof GatewayError && adding.error.status === 400 ? "That doesn't look like an email address." : explain(adding.error)) : "";
  const owner = session.role === "owner";

  function add(event: React.FormEvent) {
    event.preventDefault();
    adding.mutate(email.trim(), { onSuccess: () => setEmail("") });
  }

  return (
    <Sheet title={`Guests of ${compartment.name}`} onClose={onClose}>
      {compartment.guests.length ? (
        <ul className="rows guests">
          {compartment.guests.map((guest) => (
            <li key={guest.email} className="row">
              <span className="row-text">
                <span className="row-name">{guest.email}</span>
                <span className="row-meta">Guest</span>
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="sheet-body quiet">No Guests yet.</p>
      )}
      {owner ? (
        <form className="name-form" onSubmit={add}>
          <label htmlFor="guest-email">Add a Guest</label>
          <input id="guest-email" type="email" value={email} onChange={(event) => setEmail(event.target.value)} autoComplete="off" placeholder="their Cloudflare Access email" aria-describedby="guest-note guest-error" />
          <p id="guest-note" className="quiet">
            They sign in with this email and see only the Compartments shared with it. Add it to the Access policy too.
          </p>
          {error && (
            <p id="guest-error" className="error" role="alert">
              {error}
            </p>
          )}
          <div className="sheet-actions">
            <button type="button" className="button" onClick={onClose}>
              Done
            </button>
            <button className="button primary" disabled={busy || !email.trim()}>
              {busy ? "Adding…" : "Add Guest"}
            </button>
          </div>
        </form>
      ) : (
        <>
          <p className="quiet">Only the Owner adds Guests.</p>
          <div className="sheet-actions">
            <button className="button" onClick={onClose}>
              Done
            </button>
          </div>
        </>
      )}
    </Sheet>
  );
}

function RenameSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [name, setName] = useState(compartment.name);
  const renaming = useRenameCompartment(session, compartment);
  const busy = renaming.isPending || renaming.isSuccess;
  const error = renaming.error ? (renaming.error instanceof GatewayError && renaming.error.clash ? "Another Compartment already has this name." : explain(renaming.error)) : "";

  function rename(event: React.FormEvent) {
    event.preventDefault();
    renaming.mutateAsync(name.trim()).then(onClose, () => undefined);
  }

  return (
    <Sheet title={`Rename ${compartment.name}`} onClose={onClose}>
      <form className="name-form" onSubmit={rename}>
        <label htmlFor="rename-compartment">New name</label>
        <input id="rename-compartment" value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" aria-describedby="rename-compartment-error" />
        {error && (
          <p id="rename-compartment-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={busy || !name.trim() || name.trim() === compartment.name}>
            {busy ? "Renaming…" : "Rename"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function ShredSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [typed, setTyped] = useState("");
  const shredding = useShredCompartment(session, compartment);
  const busy = shredding.isPending || shredding.isSuccess;
  const error = shredding.error ? explain(shredding.error) : "";
  const notice = useNotice();

  function shred(event: React.FormEvent) {
    event.preventDefault();
    shredding.mutateAsync(typed).then(
      () => (notice({ text: `${compartment.name} is Shredded.` }), onClose()),
      () => undefined,
    );
  }

  return (
    <Sheet title={`Shred ${compartment.name}?`} onClose={onClose}>
      <p className="sheet-body">
        Everything in it goes, for you and every Guest: its files, its Trash and its Versions.{" "}
        Its storage is deleted. It can't be restored, not even with the
        Recovery Phrase.
      </p>
      <form className="name-form" onSubmit={shred}>
        <label htmlFor="shred-name">
          Type <b>{compartment.name}</b> to confirm
        </label>
        <input id="shred-name" value={typed} onChange={(event) => setTyped(event.target.value)} autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="shred-error" />
        {error && (
          <p id="shred-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button danger" disabled={busy || !same(typed, compartment.name)}>
            {busy ? "Shredding…" : "Shred"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** Names a new Compartment; its name titles the two Telegram channels. */
export function NewCompartment({ session, onClose }: { session: Session; onClose: () => void }) {
  const [name, setName] = useState("");
  const [always, setAlways] = useState(true);
  const [secure, setSecure] = useState(false);
  const [needs, setNeeds] = useState<Promise<string> | "open">(); // phrase C, before a secure one is made
  const [error, setError] = useState("");
  const making = useMakeCompartment(session);
  const busy = making.isPending || making.isSuccess;
  const notice = useNotice();
  const gateway = useStatus();
  const refreshStatus = useRefreshStatus();

  function make(event?: React.FormEvent) {
    event?.preventDefault();
    const first = secure ? phraseCFirst(session, gateway.data?.secure) : undefined;
    if (first) return setNeeds(first);
    setNeeds(undefined);
    setError("");
    making.mutateAsync({ name: name.trim(), secure, always }).then(
      () => (notice({ text: `Made ${name.trim()}. Share it from its ⋯ menu.` }), onClose()),
      (err) => (err instanceof GatewayError && err.status === 423 ? setNeeds("open") : setError(explain(err))),
    );
  }

  const ready = async () => {
    await refreshStatus();
    setNeeds(undefined);
    making.mutateAsync({ name: name.trim(), secure: true, always }).then(
      () => (notice({ text: `Made ${name.trim()}, sealed under phrase C too. Share it from its ⋯ menu.` }), onClose()),
      (err) => setError(explain(err)),
    );
  };
  if (needs === "open") return <OpenSecure session={session} onOpened={ready} onClose={() => setNeeds(undefined)} />;
  if (needs) return <MakePhraseC session={session} making={needs} onMade={ready} onClose={() => setNeeds(undefined)} />;

  return (
    <Sheet title="New Compartment" onClose={onClose}>
      <form className="name-form" onSubmit={make}>
        <label htmlFor="compartment-name">Name</label>
        <input id="compartment-name" value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" aria-describedby="compartment-note compartment-error" />
        <p id="compartment-note" className="quiet">
          {secure
            ? "Sealed under Recovery Phrase C too, name included. It stays closed after each Unlock until phrase C is typed."
            : "Telegram can read this name: it titles the Compartment's two channels. Everything inside stays encrypted."}
        </p>
        <label className="check">
          <input type="checkbox" checked={always} onChange={(event) => setAlways(event.target.checked)} />
          Ask for a File Password on every upload
        </label>
        {gateway.data?.phrases === 2 && (
          <label className="check">
            <input type="checkbox" checked={secure} onChange={(event) => setSecure(event.target.checked)} />
            Secure: needs phrase C to open
          </label>
        )}
        {error && (
          <p id="compartment-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={busy || !name.trim()}>
            {busy ? "Making…" : secure && !gateway.data?.secure ? "Next: phrase C" : "Make Compartment"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
