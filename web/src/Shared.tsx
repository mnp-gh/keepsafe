// The Shared tab: Compartments (ADR-0010), each opened like a folder, and
// the sheets that share, hand over and Shred one.
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { GatewayError, asking, compartments, keeper, setAsking, type Compartment, type Session } from "./gateway";
import { Icon, Sheet, explain, formatSize, useNotice, type IconName } from "./ui";

/** Names are compared as the Gateway compares file names: NFC, case-folded. */
const same = (a: string, b: string) => a.normalize("NFC").toLowerCase() === b.normalize("NFC").toLowerCase();

export const sameEmail = (a?: string, b?: string) => !!a && !!b && a.toLowerCase() === b.toLowerCase();

export function useCompartments(session: Session) {
  return useQuery({ queryKey: ["compartments"], queryFn: () => compartments(session) });
}

/** The Compartments, as rows that open like folders. */
export function SharedList({ session, onOpen }: { session: Session; onOpen: (compartment: Compartment) => void }) {
  const list = useCompartments(session);
  const owner = session.role === "owner";
  return (
    <>
      <h1 className="section">
        Shared
        {list.data && <span className="number">{list.data.length}</span>}
      </h1>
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
      {list.data?.length === 0 && (
        <p className="quiet empty">
          {owner
            ? "Nothing shared yet. Make a Compartment with the + button, then share it with a Guest from its ⋯ menu."
            : "Nothing is shared with you yet."}
        </p>
      )}
      {!!list.data?.length && (
        <ul className="rows">
          {list.data.map((compartment) => (
            <li key={compartment.id} className="row">
              <button className="row-main" onClick={() => onOpen(compartment)}>
                <Icon name="compartment" />
                <span className="row-text">
                  <span className="row-name">{compartment.name}</span>
                  <span className="row-meta">{["Compartment", compartment.size > 0 && formatSize(compartment.size)].filter(Boolean).join(" · ")}</span>
                </span>
                <SharingWord compartment={compartment} viewer={session.identity} />
              </button>
              <CompartmentActions session={session} compartment={compartment} />
            </li>
          ))}
        </ul>
      )}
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
  const [sheet, setSheet] = useState<"menu" | "guests" | "keeper" | "shred" | "details" | null>(null);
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
            {owner && <AskingToggle session={session.in(compartment.id)} spaceKey={compartment.id} />}
            {owner && compartment.stores && (
              <button className="sheet-item" onClick={() => setSheet("details")}>
                More details
              </button>
            )}
            {!kept &&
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
      {sheet === "shred" && <ShredSheet session={session} compartment={compartment} onClose={close} />}
      {sheet === "details" && <DetailsSheet compartment={compartment} onClose={close} />}
    </>
  );
}

/** Where the Compartment lives in the Storage Backend, for the Owner. */
function DetailsSheet({ compartment, onClose }: { compartment: Compartment; onClose: () => void }) {
  const stores = compartment.stores ?? [];
  const legacy = stores.some((store) => store.role === "content" && store.title === compartment.name);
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
              <span className="row-meta">ID {store.id}</span>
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
      await session.in().call("POST", `/compartments/${compartment.id}/guests`, { email: email.trim() });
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
      await session.in().call("POST", `/compartments/${compartment.id}/keeper`, { email: email.trim(), telegram: handle, password });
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
      await session.in().call("DELETE", `/compartments/${compartment.id}`, { name: typed });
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
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const client = useQueryClient();
  const notice = useNotice();

  async function make(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      const made = (await session.in().call<{ id: string }>("POST", "/compartments", { name: name.trim() }))!;
      if (!always) await setAsking(session.in(made.id), "optional");
      await client.invalidateQueries({ queryKey: ["compartments"] });
      notice({ text: `Made ${name.trim()}. Share it from its ⋯ menu.` });
      onClose();
    } catch (err) {
      setError(explain(err));
      setBusy(false);
    }
  }

  return (
    <Sheet title="New Compartment" onClose={onClose}>
      <form className="name-form" onSubmit={make}>
        <label htmlFor="compartment-name">Name</label>
        <input id="compartment-name" value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" aria-describedby="compartment-note compartment-error" />
        <p id="compartment-note" className="quiet">
          Telegram can read this name: it titles the Compartment's two channels. Everything inside stays encrypted.
        </p>
        <label className="check">
          <input type="checkbox" checked={always} onChange={(event) => setAlways(event.target.checked)} />
          Ask for a File Password on every upload
        </label>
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
            {busy ? "Making…" : "Make Compartment"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
