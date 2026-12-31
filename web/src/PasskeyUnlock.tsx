// Passkey Unlock's screens (ADR-0013): the offer after a typed Unlock, and
// its section in More. The Unlock screen's passkey button is in App.tsx.
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { GatewayError, normalizePhrase, status, unlockPasskey, type Session } from "./gateway";
import { NoUserIDError, OldRecordError, setUp, userIDOf, type PasskeyRecord } from "./passkey";
import { Confirm, Sheet, explain, useNotice } from "./ui";

const DECLINED = "obsignet.passkey.declined";

/** Whether to offer Passkey Unlock after a typed Unlock: not once this browser said "Not now". */
export function offerWanted(): boolean {
  try {
    return localStorage.getItem(DECLINED) !== "1";
  } catch {
    return true;
  }
}

function decline() {
  try {
    localStorage.setItem(DECLINED, "1");
  } catch {
    // Private mode: it is offered again next time, nothing worse.
  }
}

/** What went wrong setting up, in words. */
function why(err: unknown): string {
  if (err instanceof NoUserIDError) return `${err.message} Try another passkey manager, or this device's built-in passkeys.`;
  if (err instanceof DOMException && err.name === "NotAllowedError") return "No passkey was made. Nothing changed.";
  if (err instanceof GatewayError && err.status === 422) return "That Recovery Phrase doesn't open this drive.";
  return explain(err);
}

/** The once-per-browser offer, with the phrase just typed to Unlock. */
export function PasskeyOffer({ session, phrase, onDone }: { session: Session; phrase: string; onDone: () => void }) {
  const notice = useNotice();
  const client = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function setUpNow() {
    setBusy(true);
    setError("");
    try {
      await setUp(session, phrase);
      client.invalidateQueries({ queryKey: ["passkey"] });
      notice({ text: "Passkey Unlock is on. After a restart, tap Unlock with passkey." });
      onDone();
    } catch (err) {
      setError(why(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title="Unlock with a passkey next time?" onClose={() => (decline(), onDone())}>
      <p className="sheet-body">One tap instead of 24 words. Your Recovery Phrase is sealed under the passkey in this browser; the Gateway keeps it sealed and can't open it.</p>
      {error && (
        <p className="error sheet-body" role="alert">
          {error}
        </p>
      )}
      <div className="sheet-actions">
        <button className="button" onClick={() => (decline(), onDone())}>
          Not now
        </button>
        <button className="button primary" disabled={busy} onClick={setUpNow}>
          {busy ? "Setting up…" : "Set up passkey"}
        </button>
      </div>
    </Sheet>
  );
}

/** More's section: whether a passkey Unlocks, and setting it up, replacing or removing it. */
export function PasskeySection({ session }: { session: Session }) {
  const notice = useNotice();
  const client = useQueryClient();
  const record = useQuery({ queryKey: ["passkey"], queryFn: unlockPasskey });
  const [sheet, setSheet] = useState<"phrase" | "replace" | "remove" | null>(null);
  const [reuse, setReuse] = useState<Uint8Array<ArrayBuffer>>(); // the replaced passkey's user ID, kept so its manager overwrites it
  const [fresh, setFresh] = useState(false); // replacing with a new secret, leaving the old passkey behind
  const on = !!record.data;

  function remove() {
    return session.call("DELETE", "/unlock-passkey").then(
      () => (client.invalidateQueries({ queryKey: ["passkey"] }), notice({ text: "Passkey removed. Unlock with your Recovery Phrase from now on." })),
      (err) => notice({ text: explain(err) }),
    );
  }

  return (
    <>
      <h2 className="section">Passkey Unlock</h2>
      <dl className="facts">
        <dt>State</dt>
        <dd>{record.isPending ? <span className="quiet">Checking…</span> : record.isError ? <span className="quiet">Can't ask: {explain(record.error)}</span> : on ? "On" : "Off"}</dd>
      </dl>
      <div className="stack">
        {on ? (
          <>
            <button className="button wide" onClick={() => setSheet("replace")}>
              Replace passkey
            </button>
            <button className="button danger wide" onClick={() => setSheet("remove")}>
              Remove passkey
            </button>
            <p className="quiet">Removing means typing the Recovery Phrase after every restart.</p>
          </>
        ) : (
          <>
            <button className="button wide" disabled={!record.isSuccess} onClick={() => setSheet("phrase")}>
              Set up passkey
            </button>
            <p className="quiet">Unlock with one tap after a restart, instead of 24 words.</p>
          </>
        )}
      </div>
      {sheet === "replace" && record.data && (
        <ReplaceSheet
          record={record.data}
          onReplace={(userID) => (setReuse(userID), setFresh(false), setSheet("phrase"))}
          onFresh={() => (setReuse(undefined), setFresh(true), setSheet("phrase"))}
          onClose={() => setSheet(null)}
        />
      )}
      {sheet === "remove" && (
        <Confirm
          title="Remove the passkey?"
          body="After the next restart, you'll Unlock by typing your Recovery Phrase."
          action="Remove"
          working="Removing…"
          danger
          onConfirm={remove}
          onClose={() => setSheet(null)}
        />
      )}
      {sheet === "phrase" && (
        <PhraseSheet
          session={session}
          reuse={reuse}
          onDone={() => (
            setSheet(null),
            client.invalidateQueries({ queryKey: ["passkey"] }),
            notice({ text: fresh ? "Passkey replaced. Delete the old one in your passkey manager." : "Passkey Unlock is on." })
          )}
          onClose={() => setSheet(null)}
        />
      )}
    </>
  );
}

/**
 * Replacing: one tap on the current passkey keeps its secret, so the new one
 * overwrites it in a manager that keeps one per site and user ID. A suspected
 * leak starts fresh instead, and the old passkey is left behind.
 */
function ReplaceSheet(props: { record: PasskeyRecord; onReplace: (userID: Uint8Array<ArrayBuffer>) => void; onFresh: () => void; onClose: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function replace() {
    setBusy(true);
    setError("");
    try {
      props.onReplace(await userIDOf(props.record));
    } catch (err) {
      setError(
        err instanceof DOMException && err.name === "NotAllowedError"
          ? "Your current passkey wasn't used, so its secret can't be kept. Try again, or start fresh with a new secret."
          : `${err instanceof NoUserIDError || err instanceof OldRecordError ? "Your current passkey can't be reused." : explain(err)} Start fresh with a new secret instead.`,
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title="Replace the passkey?" onClose={props.onClose}>
      <p className="sheet-body">Use your current passkey once, then make the new one. Your passkey manager replaces the old one, which stops working.</p>
      {error && (
        <p className="error sheet-body" role="alert">
          {error}
        </p>
      )}
      <div className="sheet-actions">
        <button className="button" onClick={props.onClose}>
          Cancel
        </button>
        <button className="button primary" disabled={busy} onClick={replace}>
          {busy ? "Waiting for passkey…" : "Replace passkey"}
        </button>
      </div>
      <div className="sheet-aside">
        <p className="quiet">Think the passkey leaked? A new secret stops the old one opening anything, but the old passkey stays in your passkey manager until you delete it there.</p>
        <button className="link" onClick={props.onFresh}>
          Start fresh with a new secret
        </button>
      </div>
    </Sheet>
  );
}

/** Asks for the Recovery Phrases, then makes the passkey that seals them, reusing the replaced one's user ID if given. */
function PhraseSheet({ session, reuse, onDone, onClose }: { session: Session; reuse?: Uint8Array<ArrayBuffer>; onDone: () => void; onClose: () => void }) {
  const [phrase, setPhrase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const gateway = useQuery({ queryKey: ["status"], queryFn: status });
  const two = gateway.data?.phrases === 2;
  const words = phrase.trim() ? phrase.trim().split(/\s+/).length : 0;
  const want = two ? 48 : 24;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      const typed = normalizePhrase(phrase).split(" ");
      await setUp(session, two ? typed.slice(0, 24).join(" ") + "\n" + typed.slice(24).join(" ") : typed.join(" "), reuse);
      setPhrase("");
      onDone();
    } catch (err) {
      setError(why(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title="Set up passkey" onClose={onClose}>
      <form className="name-form" onSubmit={submit}>
        <p className="quiet">
          {two ? "Enter both Recovery Phrases once more, A then B." : "Enter your Recovery Phrase once more."} The Gateway checks {two ? "they open" : "it opens"} this drive before keeping the sealed copy.
        </p>
        <label htmlFor="passkey-phrase">{two ? "Recovery Phrases A and B" : "Recovery Phrase"}</label>
        <textarea
          id="passkey-phrase"
          value={phrase}
          onChange={(event) => setPhrase(event.target.value)}
          rows={4}
          autoComplete="off"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          aria-describedby="passkey-count passkey-error"
          aria-invalid={!!error}
        />
        <p id="passkey-count" className="quiet">
          <span className="number">{words}</span> of {want} words
        </p>
        {error && (
          <p id="passkey-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={busy || !gateway.isSuccess || words !== want}>
            {busy ? "Setting up…" : "Set up passkey"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
