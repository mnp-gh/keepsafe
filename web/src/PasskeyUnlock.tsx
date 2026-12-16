// Passkey Unlock's screens (ADR-0013): the offer after a typed Unlock, and
// its section in More. The Unlock screen's passkey button is in App.tsx.
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { GatewayError, normalizePhrase, unlockPasskey, type Session } from "./gateway";
import { NoPRFError, setUp } from "./passkey";
import { Confirm, Sheet, explain, useNotice } from "./ui";

const DECLINED = "keepsafe.passkey.declined";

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
  if (err instanceof NoPRFError) return "This passkey can't unlock Keepsafe: its passkey manager doesn't support it. Try this device's built-in passkeys instead.";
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
      await setUp(session, session.identity, phrase);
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
  const on = !!record.data;

  function remove() {
    session.call("DELETE", "/unlock-passkey").then(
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
      {sheet === "replace" && (
        <Confirm
          title="Replace the passkey?"
          body="This replaces the passkey that unlocks Keepsafe now. The old one stops working."
          action="Replace"
          onConfirm={() => setSheet("phrase")}
          onClose={() => setSheet((open) => (open === "replace" ? null : open))}
        />
      )}
      {sheet === "remove" && (
        <Confirm
          title="Remove the passkey?"
          body="After the next restart, you'll Unlock with your 24-word Recovery Phrase."
          action="Remove"
          danger
          onConfirm={remove}
          onClose={() => setSheet(null)}
        />
      )}
      {sheet === "phrase" && (
        <PhraseSheet
          session={session}
          onDone={() => (setSheet(null), client.invalidateQueries({ queryKey: ["passkey"] }), notice({ text: "Passkey Unlock is on." }))}
          onClose={() => setSheet(null)}
        />
      )}
    </>
  );
}

/** Asks for the Recovery Phrase, then makes the passkey that seals it. */
function PhraseSheet({ session, onDone, onClose }: { session: Session; onDone: () => void; onClose: () => void }) {
  const [phrase, setPhrase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const words = phrase.trim() ? phrase.trim().split(/\s+/).length : 0;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await setUp(session, session.identity, normalizePhrase(phrase));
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
        <p className="quiet">Enter your Recovery Phrase once more. The Gateway checks it opens this drive before keeping the sealed copy.</p>
        <label htmlFor="passkey-phrase">Recovery Phrase</label>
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
          <span className="number">{words}</span> of 24 words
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
          <button className="button primary" disabled={busy || words !== 24}>
            {busy ? "Setting up…" : "Set up passkey"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
