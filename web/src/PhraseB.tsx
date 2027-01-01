// Adding Recovery Phrase B to a drive not yet migrated (#265): More's
// section, then phrase B shown once, three of its words typed back, and a
// passkey tap so Passkey Unlock keeps working.
import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { GatewayError, unlockPasskey, type Session } from "./gateway";
import { addPhraseB } from "./passkey";
import { Sheet, explain, useNotice } from "./ui";

type Step = { name: "show" } | { name: "check"; positions: number[] } | { name: "passkey" };

/** Three random word positions, 1 to words, in order. */
export function pickPositions(words = 24): number[] {
  const all = Array.from({ length: words }, (_, i) => i + 1);
  for (let i = all.length - 1; i > 0; i--) {
    const j = crypto.getRandomValues(new Uint32Array(1))[0] % (i + 1);
    [all[i], all[j]] = [all[j], all[i]];
  }
  return all.slice(0, 3).sort((a, b) => a - b);
}

/** More's section, shown while the drive has one Recovery Phrase. */
export function PhraseBSection({ session }: { session: Session }) {
  const notice = useNotice();
  const client = useQueryClient();
  const [phrase, setPhrase] = useState<string>();
  const [step, setStep] = useState<Step>({ name: "show" });
  const [busy, setBusy] = useState(false);

  async function start() {
    setBusy(true);
    try {
      setPhrase((await session.call<{ phrase: string }>("POST", "/key-b"))!.phrase);
      setStep({ name: "show" });
    } catch (err) {
      notice({ text: explain(err) });
    } finally {
      setBusy(false);
    }
  }

  function finish(text: string) {
    setPhrase(undefined);
    client.invalidateQueries({ queryKey: ["status"] });
    client.invalidateQueries({ queryKey: ["passkey"] });
    notice({ text });
  }

  async function added() {
    if (await unlockPasskey().catch(() => null)) setStep({ name: "passkey" });
    else finish("Phrase B added. Unlocking now takes both phrases.");
  }

  return (
    <>
      <h2 className="section">Recovery Phrase B</h2>
      <div className="stack">
        <button className="button wide" disabled={busy} onClick={start}>
          {busy ? "Making phrase B…" : "Add phrase B"}
        </button>
        <p className="quiet">
          This drive has one Recovery Phrase. A second, phrase B, gives the second layer of encryption its own key, so breaking one cipher isn't enough to read anything. Unlocking will take both, and after the next restart each browser asks you once to confirm the Gateway's new fingerprints, which <code>obsignet fingerprint</code> shows.
        </p>
      </div>
      {phrase && step.name === "show" && <ShowSheet phrase={phrase} onNext={() => setStep({ name: "check", positions: pickPositions() })} onClose={() => setPhrase(undefined)} />}
      {phrase && step.name === "check" && (
        <CheckPhrase
          session={session}
          letter="B"
          positions={step.positions}
          label={(position) => `Word ${position}`}
          action="Add phrase B"
          busyAction="Adding…"
          onConfirmed={added}
          onBack={() => setStep({ name: "show" })}
          onClose={() => setPhrase(undefined)}
        />
      )}
      {phrase && step.name === "passkey" && (
        <PasskeySheet
          session={session}
          phrase={phrase}
          onDone={() => finish("Phrase B added. Unlocking now takes both phrases; your passkey holds both.")}
          onSkip={() =>
            session.call("DELETE", "/unlock-passkey").then(
              () => finish("Phrase B added. Passkey Unlock is off until you set it up again."),
              () => finish("Phrase B added. Your passkey no longer Unlocks; set it up again below."),
            )
          }
        />
      )}
    </>
  );
}

/** Phrase B, shown once, numbered. */
function ShowSheet({ phrase, onNext, onClose }: { phrase: string; onNext: () => void; onClose: () => void }) {
  return (
    <Sheet title="Recovery Phrase B" onClose={onClose}>
      <p className="sheet-body warning">Write these 24 words down, labelled B, and keep them with phrase A. They are shown only once. Losing either phrase loses the drive.</p>
      <ol className="phrase-words">
        {phrase.split(" ").map((word, i) => (
          <li key={i}>
            <span className="number">{i + 1}</span>
            {word}
          </li>
        ))}
      </ol>
      <div className="sheet-actions">
        <button className="button" onClick={onClose}>
          Cancel
        </button>
        <button className="button primary" onClick={onNext}>
          I've written it down
        </button>
      </div>
    </Sheet>
  );
}

/** Three words of phrase B or C typed back; the phrase takes effect when they match. */
export function CheckPhrase(props: {
  session: Session;
  letter: "B" | "C";
  positions: number[];
  label: (position: number) => string;
  action: string;
  busyAction: string;
  onConfirmed: () => void;
  onBack: () => void;
  onClose: () => void;
}) {
  const [words, setWords] = useState<Record<number, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const filled = props.positions.every((position) => words[position]?.trim());
  const id = props.letter.toLowerCase();

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await props.session.call("POST", `/key-${id}/confirm`, { words });
      props.onConfirmed();
    } catch (err) {
      setError(err instanceof GatewayError && err.status === 422 ? `A word doesn't match. Check what you wrote down, or go back to see phrase ${props.letter} again.` : explain(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title={`Check phrase ${props.letter}`} onClose={props.onClose}>
      <form className="name-form" onSubmit={submit}>
        <p className="quiet">Type these words from what you wrote down.</p>
        {props.positions.map((position) => (
          <div className="field" key={position}>
            <label htmlFor={`word-${id}-${position}`}>{props.label(position)}</label>
            <input
              id={`word-${id}-${position}`}
              value={words[position] ?? ""}
              onChange={(event) => setWords({ ...words, [position]: event.target.value })}
              autoComplete="off"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              aria-describedby={error ? `phrase-${id}-error` : undefined}
            />
          </div>
        ))}
        {error && (
          <p id={`phrase-${id}-error`} className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={props.onBack}>
            Back
          </button>
          <button className="button primary" disabled={busy || !filled}>
            {busy ? props.busyAction : props.action}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** One passkey tap, so the passkey holds both phrases. */
function PasskeySheet({ session, phrase, onDone, onSkip }: { session: Session; phrase: string; onDone: () => void; onSkip: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function reseal() {
    setBusy(true);
    setError("");
    try {
      const record = await unlockPasskey();
      if (!record) return onSkip();
      await addPhraseB(session, record, phrase);
      onDone();
    } catch (err) {
      setError(err instanceof DOMException && err.name === "NotAllowedError" ? "The passkey wasn't used. Try again, or skip it." : explain(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Sheet title="Keep Passkey Unlock?" onClose={onSkip}>
      <p className="sheet-body">Phrase B is added. Your passkey holds phrase A only, so it can't Unlock any more. Use it once to seal both phrases under it.</p>
      {error && (
        <p className="error sheet-body" role="alert">
          {error}
        </p>
      )}
      <div className="sheet-actions">
        <button className="button" onClick={onSkip}>
          Turn it off
        </button>
        <button className="button primary" disabled={busy} onClick={reseal}>
          {busy ? "Waiting for passkey…" : "Use passkey"}
        </button>
      </div>
    </Sheet>
  );
}
