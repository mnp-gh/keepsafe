// The Shared tab: Compartments (ADR-0010), each opened like a folder, and
// the sheets that share, hand over and Shred one.
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { GatewayError, asking, compartments, keeper, protection, sameScheme, schemeName, setAccounts, setAsking, setScheme, spaceUse, spread, survivesNow, namesOf, status, survives, type Compartment, type Scheme, type Session } from "./gateway";
import { MakePhraseC, OpenSecure } from "./Secure";
import { Confirm, Icon, Sheet, explain, formatSize, useNotice, type IconName } from "./ui";

/** Names are compared as the Gateway compares file names: NFC, case-folded. */
const same = (a: string, b: string) => a.normalize("NFC").toLowerCase() === b.normalize("NFC").toLowerCase();

export const sameEmail = (a?: string, b?: string) => !!a && !!b && a.toLowerCase() === b.toLowerCase();

/** The Compartments that can be opened: a closed secure one has no name until phrase C is typed. */
export function useCompartments(session: Session) {
  return useQuery({ queryKey: ["compartments"], queryFn: () => compartments(session), select: (all: Compartment[]) => all.filter((each) => !each.closed) });
}

/** The Compartments, as rows that open like folders; closed secure ones as one row that asks for phrase C. */
export function SharedList({ session, onOpen }: { session: Session; onOpen: (compartment: Compartment) => void }) {
  const all = useQuery({ queryKey: ["compartments"], queryFn: () => compartments(session) });
  const list = { ...all, data: all.data?.filter((each) => !each.closed) };
  const closed = all.data?.filter((each) => each.closed).length ?? 0;
  const owner = session.role === "owner";
  const gateway = useQuery({ queryKey: ["status"], queryFn: status, enabled: owner });
  const [opening, setOpening] = useState(false);
  const [closing, setClosing] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();

  async function closeSecure() {
    setClosing(true);
    try {
      await session.in().call("POST", "/secure/close");
      session.forgetSecure();
      await Promise.all([client.invalidateQueries({ queryKey: ["status"] }), client.invalidateQueries({ queryKey: ["compartments"] })]);
      notice({ text: "Secure Compartments closed. Phrase C opens them again." });
    } catch (err) {
      notice({ text: explain(err) });
    } finally {
      setClosing(false);
    }
  }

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
  const kept = keeper(compartment);
  return (
    <span className="sharing">
      {kept ? (
        <>Kept by {sameEmail(kept.email, viewer) ? "you" : kept.email}</>
      ) : compartment.guests.length ? (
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
export function useAsking(session: Session, spaceKey: string, enabled = true) {
  const client = useQueryClient();
  const notice = useNotice();
  const query = useQuery({ queryKey: ["settings", spaceKey], queryFn: () => asking(session), enabled });
  const always = query.data !== "optional";
  const toggle = () =>
    setAsking(session, always ? "optional" : "always").then(
      () => client.invalidateQueries({ queryKey: ["settings", spaceKey] }),
      (err) => notice({ text: explain(err) }),
    );
  return { always, ready: query.isSuccess, toggle };
}

/** The setting as a two-line sheet item or switch row. */
export function AskingToggle({ session, spaceKey }: { session: Session; spaceKey: string }) {
  const { always, ready, toggle } = useAsking(session, spaceKey);
  return (
    <button className="sheet-item two-line" role="switch" aria-checked={always} disabled={!ready} onClick={toggle}>
      Ask for a File Password on every upload
      <span className="sheet-reason">{always ? "On: skipping it takes a second tap." : "Off: a File Password is offered."}</span>
    </button>
  );
}

/** A space's protection (#362), for the Owner. */
export function useProtection(session: Session, spaceKey: string, enabled = true) {
  return useQuery({ queryKey: ["protection", spaceKey], queryFn: () => protection(session), enabled });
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

/** Choosing how new files in a space are kept (#362). Files already stored keep theirs. */
export function ProtectionSheet({ session, spaceKey, title, space, onClose }: { session: Session; spaceKey: string; title: string; space: string; onClose: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const client = useQueryClient();
  const notice = useNotice();
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState<Scheme | null>(null); // asked first (#465)
  const choose = (scheme: Scheme) => (!data || sameScheme(scheme, data.scheme) ? onClose() : setConfirming(scheme));
  const change = async (scheme: Scheme) => {
    setBusy(true);
    try {
      await setScheme(session, scheme);
      await client.invalidateQueries({ queryKey: ["protection", spaceKey] });
      client.invalidateQueries({ queryKey: ["status"] });
      onClose();
    } catch (err) {
      notice({ text: explain(err) });
      setBusy(false);
    }
  };
  if (confirming && data) {
    const now = confirming.copies ? null : spread(confirming, data.places, data.telegram);
    return (
      <Confirm
        title={`Change to ${schemeName(confirming)}?`}
        body={
          <>
            New files in {space} will be kept as {schemeName(confirming)}: {survivesNow(confirming, data.places, data.telegram).toLowerCase()}, and each takes {spaceUse(confirming).replace(" the space", "")} its size.
            {now && now.short > 0 && !now.copies && ` Some accounts hold more than one piece until then, so those files count as less protected.`} Files already stored keep the protection they have.
          </>
        }
        action="Change"
        working="Changing…"
        onConfirm={() => change(confirming)}
        onClose={() => setConfirming(null)}
      />
    );
  }
  return (
    <Sheet title={title} onClose={onClose}>
      <p className="sheet-body quiet">For new files. Files already stored keep the protection they have.</p>
      <div className="sheet-list" role="radiogroup" aria-label="Protection">
        {data?.offered.map((scheme) => {
          const current = sameScheme(scheme, data.scheme);
          return (
            <button key={schemeName(scheme)} className="sheet-item" role="radio" aria-checked={current} disabled={busy} onClick={() => choose(scheme)}>
              <span className="sheet-text">
                {schemeName(scheme)}
                <span className="sheet-reason">
                  {survivesNow(scheme, data.places, data.telegram)} · {spaceUse(scheme)}
                </span>
              </span>
              {current && <Icon name="check" size={20} />}
            </button>
          );
        })}
      </div>
    </Sheet>
  );
}

/** Which accounts a Compartment keeps its files on, as a two-line sheet item, where it can choose (#424). */
function AccountsItem({ session, spaceKey, onOpen }: { session: Session; spaceKey: string; onOpen: () => void }) {
  const { data } = useProtection(session, spaceKey);
  if (!data?.accounts) return null;
  return (
    <button className="sheet-item two-line" onClick={onOpen}>
      Accounts
      <span className="sheet-reason">{data.accounts.length === 0 ? "Every Storage Account" : data.accounts.join(", ")}</span>
    </button>
  );
}

/** Choosing the only accounts a Compartment keeps its files on (#424): every one checked means every one, added later too. */
function AccountsSheet({ session, spaceKey, title, onClose }: { session: Session; spaceKey: string; title: string; onClose: () => void }) {
  const { data } = useProtection(session, spaceKey);
  const gateway = useQuery({ queryKey: ["status"], queryFn: status });
  const client = useQueryClient();
  const notice = useNotice();
  const all = (gateway.data?.accounts ?? []).filter((account) => account.id !== "" && !account.removed).map((account) => account.id);
  const names = namesOf(gateway.data?.accounts);
  const [picked, setPicked] = useState<string[] | null>(null);
  const chosen = picked ?? (data?.accounts?.length ? data.accounts : all);
  const [busy, setBusy] = useState(false);
  const flip = (id: string) => setPicked(chosen.includes(id) ? chosen.filter((each) => each !== id) : [...chosen, id]);
  const save = async () => {
    setBusy(true);
    try {
      await setAccounts(session, all.every((id) => chosen.includes(id)) ? [] : chosen);
      await client.invalidateQueries({ queryKey: ["protection", spaceKey] });
      client.invalidateQueries({ queryKey: ["status"] });
      client.invalidateQueries({ queryKey: ["compartments"] }); // its Journal may have moved (#424)
      notice({ text: "Accounts saved. Files elsewhere move in the background." });
      onClose();
    } catch (err) {
      notice({ text: explain(err) });
      setBusy(false);
    }
  };
  return (
    <Sheet title={title} onClose={onClose}>
      <p className="sheet-body quiet">New files go only to the accounts checked; files already elsewhere move onto them in the background. Telegram keeps one piece of each, as for every file.</p>
      <div className="sheet-list" role="group" aria-label="Accounts">
        {all.map((id) => {
          const on = chosen.includes(id);
          return (
            <button key={id} className="sheet-item" role="checkbox" aria-checked={on} disabled={busy} onClick={() => flip(id)}>
              <span className="sheet-text">{names(id)}</span>
              {on && <Icon name="check" size={20} />}
            </button>
          );
        })}
      </div>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" disabled={busy || chosen.length === 0} aria-busy={busy} onClick={save}>
          {busy ? "Saving…" : chosen.length === 0 ? "Check at least one" : "Save"}
        </button>
      </div>
    </Sheet>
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

function CompartmentActions({ session, compartment }: { session: Session; compartment: Compartment }) {
  const [sheet, setSheet] = useState<"menu" | "guests" | "keeper" | "shred" | "details" | "rename" | "protection" | "accounts" | null>(null);
  const close = () => setSheet(null);
  const owner = session.role === "owner";
  const kept = keeper(compartment);
  const mayShred = owner || sameEmail(kept?.email, session.identity);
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
            {owner && <AccountsItem session={session.in(compartment.id)} spaceKey={compartment.id} onOpen={() => setSheet("accounts")} />}
            {owner && compartment.stores && (
              <button className="sheet-item" onClick={() => setSheet("details")}>
                More details
              </button>
            )}
            {!kept &&
              !compartment.on_accounts &&
              (owner ? (
                <button className="sheet-item" onClick={() => setSheet("keeper")}>
                  Make Keeper
                </button>
              ) : (
                <Barred label="Make Keeper" reason="Only the Owner chooses the Keeper." />
              ))}
            {mayShred ? (
              <button className="sheet-item danger" onClick={() => setSheet("shred")}>
                Shred
              </button>
            ) : (
              <Barred label="Shred" reason="Only the Owner or the Keeper can Shred this." danger />
            )}
          </div>
        </Sheet>
      )}
      {sheet === "guests" && <GuestsSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "keeper" && <KeeperSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "protection" && <ProtectionSheet session={session.in(compartment.id)} spaceKey={compartment.id} title={`Protection for ${compartment.name}`} space={compartment.name} onClose={close} />}
      {sheet === "accounts" && <AccountsSheet session={session.in(compartment.id)} spaceKey={compartment.id} title={`Accounts for ${compartment.name}`} onClose={close} />}
      {sheet === "shred" && <ShredSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "details" && <DetailsSheet compartment={compartment} onClose={close} />}
      {sheet === "rename" && <RenameSheet session={session} compartment={compartment} onClose={close} />}
    </>
  );
}

/** Where the Compartment lives in the Storage Backend, for the Owner. */
/** Where a Journal Store on the accounts is kept (#424): two accounts, or one and Telegram. */
const journalOn = (on: string[] | undefined, names: (id: string) => string) => (on?.length ? `On ${on.map(names).join(" and ")}` : "On both Journal Accounts");

function DetailsSheet({ compartment, onClose }: { compartment: Compartment; onClose: () => void }) {
  const stores = compartment.stores ?? [];
  const legacy = stores.some((store) => store.role === "content" && store.title === compartment.name);
  const gateway = useQuery({ queryKey: ["status"], queryFn: status }); // for the accounts' names (#457)
  return (
    <Sheet title={compartment.name} onClose={onClose}>
      <p className="sheet-body quiet">
        {legacy
          ? "Made before names were sealed: the Storage Backend sees this Compartment's name as its title."
          : "The Storage Backend sees only these titles. The name is sealed under your Recovery Phrase."}
      </p>
      <dl className="facts">
        {stores.map((store) => (
          <Fragment key={store.id}>
            <dt>{store.role === "content" ? "Content Store" : "Journal Store"}</dt>
            <dd>
              <code>{store.title}</code>
              <span className="row-meta">{store.id ? `ID ${store.id}` : journalOn(store.on, namesOf(gateway.data?.accounts))}</span>
            </dd>
          </Fragment>
        ))}
      </dl>
    </Sheet>
  );
}

function GuestsSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [email, setEmail] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();
  const owner = session.role === "owner";

  async function add(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await session.in(undefined, !!compartment.secure).call("POST", `/compartments/${compartment.id}/guests`, { email: email.trim() });
      setEmail("");
      await client.invalidateQueries({ queryKey: ["compartments"] });
    } catch (err) {
      setError(err instanceof GatewayError && err.status === 400 ? "That doesn't look like an email address." : explain(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title={`Guests of ${compartment.name}`} onClose={onClose}>
      {compartment.guests.length ? (
        <ul className="rows guests">
          {compartment.guests.map((guest) => (
            <li key={guest.email} className="row">
              <span className="row-text">
                <span className="row-name">{guest.email}</span>
                <span className="row-meta">{guest.telegram ? `Keeper · ${guest.telegram} on Telegram` : "Guest"}</span>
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

function KeeperSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [email, setEmail] = useState(compartment.guests[0]?.email ?? "");
  const [telegram, setTelegram] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();

  async function hand(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      const handle = telegram.trim().startsWith("@") ? telegram.trim() : `@${telegram.trim()}`;
      await session.in(undefined, !!compartment.secure).call("POST", `/compartments/${compartment.id}/keeper`, { email: email.trim(), telegram: handle, password });
      setPassword("");
      await client.invalidateQueries({ queryKey: ["compartments"] });
      notice({ text: `${email.trim()} is now the Keeper of ${compartment.name}.` });
      onClose();
    } catch (err) {
      const status = err instanceof GatewayError ? err.status : 0;
      setError(
        status === 422
          ? `Telegram refused: ${(err as Error).message.replace(/^.*telegram: /, "")}. Check the @username and the password; the Guest may need to be a mutual contact of the Storage Account.`
          : status === 409
            ? "This Compartment already has a Keeper."
            : status === 400
              ? "Fill in the Guest's email, their Telegram @username and the password."
              : explain(err),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title={`Make Keeper of ${compartment.name}`} onClose={onClose}>
      <p className="sheet-body">
        The Keeper owns this Compartment's two Telegram channels and can delete them, Shredding it, without you or the Gateway. <b>This can't be undone.</b>
      </p>
      <form className="name-form" onSubmit={hand}>
        <label htmlFor="keeper-email">Guest</label>
        {compartment.guests.length ? (
          <select id="keeper-email" value={email} onChange={(event) => setEmail(event.target.value)}>
            {compartment.guests.map((guest) => (
              <option key={guest.email} value={guest.email}>
                {guest.email}
              </option>
            ))}
          </select>
        ) : (
          <input id="keeper-email" type="email" value={email} onChange={(event) => setEmail(event.target.value)} autoComplete="off" placeholder="their Cloudflare Access email" />
        )}
        <label htmlFor="keeper-telegram">Their Telegram username</label>
        <input id="keeper-telegram" value={telegram} onChange={(event) => setTelegram(event.target.value)} autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="@username" />
        <label htmlFor="keeper-password">Storage Account's 2FA password</label>
        <input id="keeper-password" type="password" value={password} onChange={(event) => setPassword(event.target.value)} autoComplete="off" aria-describedby="keeper-note keeper-error" />
        <p id="keeper-note" className="quiet">
          Telegram asks for it to hand a channel over. It is sealed to the Gateway, used once and never kept.
        </p>
        {error && (
          <p id="keeper-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={busy || !email.trim() || !telegram.trim() || !password}>
            {busy ? "Handing over…" : "Make Keeper"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** Renames a Compartment, the Owner's alone (#291); a name another Compartment has is refused. */
function RenameSheet({ session, compartment, onClose }: { session: Session; compartment: Compartment; onClose: () => void }) {
  const [name, setName] = useState(compartment.name);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();

  async function rename(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await session.in(undefined, !!compartment.secure).call("POST", `/compartments/${compartment.id}/rename`, { name: name.trim() });
      onClose();
      await client.invalidateQueries({ queryKey: ["compartments"] });
    } catch (err) {
      setError(err instanceof GatewayError && err.clash ? "Another Compartment already has this name." : explain(err));
      setBusy(false);
    }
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
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();
  const kept = keeper(compartment);

  async function shred(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await session.in(undefined, !!compartment.secure).call("DELETE", `/compartments/${compartment.id}`, { name: typed });
      notice({ text: `${compartment.name} is Shredded.` });
      onClose();
      await client.invalidateQueries({ queryKey: ["compartments"] });
    } catch (err) {
      setError(explain(err));
      setBusy(false);
    }
  }

  return (
    <Sheet title={`Shred ${compartment.name}?`} onClose={onClose}>
      <p className="sheet-body">
        Everything in it goes, for you and every Guest: its files, its Trash and its Versions.{" "}
        {kept ? "Its Telegram channels are emptied; only the Keeper can delete them." : "Its two Telegram channels are deleted."} It can't be restored, not even with the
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
  const [needs, setNeeds] = useState<"make" | "open">(); // phrase C, before a secure one is made
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();
  const gateway = useQuery({ queryKey: ["status"], queryFn: status });

  async function make(event?: React.FormEvent) {
    event?.preventDefault();
    if (secure && !gateway.data?.secure) return setNeeds("make");
    if (secure && gateway.data?.secure === "closed") return setNeeds("open");
    setNeeds(undefined);
    setBusy(true);
    setError("");
    try {
      const made = (await session.in(undefined, secure).call<{ id: string }>("POST", "/compartments", { name: name.trim(), secure }))!;
      if (!always) await setAsking(session.in(made.id, secure), "optional");
      await client.invalidateQueries({ queryKey: ["compartments"] });
      notice({ text: `Made ${name.trim()}. Share it from its ⋯ menu.` });
      onClose();
    } catch (err) {
      setBusy(false);
      if (err instanceof GatewayError && err.status === 423) return setNeeds("open"); // closed since
      setError(explain(err));
    }
  }

  // Phrase C first, then the secure Compartment is made with the name typed.
  const ready = async () => {
    await client.invalidateQueries({ queryKey: ["status"] });
    setNeeds(undefined);
    setBusy(true);
    try {
      const made = (await session.in(undefined, true).call<{ id: string }>("POST", "/compartments", { name: name.trim(), secure: true }))!;
      if (!always) await setAsking(session.in(made.id, true), "optional");
      await client.invalidateQueries({ queryKey: ["compartments"] });
      notice({ text: `Made ${name.trim()}, sealed under phrase C too. Share it from its ⋯ menu.` });
      onClose();
    } catch (err) {
      setError(explain(err));
      setBusy(false);
    }
  };
  if (needs === "make") return <MakePhraseC session={session} onMade={ready} onClose={() => setNeeds(undefined)} />;
  if (needs === "open") return <OpenSecure session={session} onOpened={ready} onClose={() => setNeeds(undefined)} />;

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
