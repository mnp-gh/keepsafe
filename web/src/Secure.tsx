// Secure Compartments (#250): sealed under Recovery Phrase C too, a third
// key of 48 words, C1 then C2. Making phrase C shows it once and asks for
// three words back, as phrase B does; opening takes all 48 in one box.
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { GatewayError, type Session } from "./gateway";
import { pickPositions } from "./PhraseB";
import { Sheet, explain } from "./ui";

/** Where word position (1 to 48) falls: its half and its number there. */
const place = (position: number) => (position > 24 ? `C2 word ${position - 24}` : `C1 word ${position}`);

/** Makes phrase C: asks the Gateway for it, shows it once, then takes three words back. */
export function MakePhraseC({ session, onMade, onClose }: { session: Session; onMade: () => void; onClose: () => void }) {
  const client = useQueryClient();
  const [phrase, setPhrase] = useState<string>();
  const [positions, setPositions] = useState<number[]>();
  const [error, setError] = useState("");

  useEffect(() => {
    let live = true;
    session.newKeyC().then(
      (made) => live && setPhrase(made),
      (err) => live && setError(explain(err)),
    );
    return () => {
      live = false;
    };
  }, [session]);

  if (error || !phrase) {
    return (
      <Sheet title="Recovery Phrase C" onClose={onClose}>
        {error ? (
          <p className="error sheet-body" role="alert">
            {error}
          </p>
        ) : (
          <p className="sheet-body quiet" role="status">
            Making phrase C…
          </p>
        )}
        <div className="sheet-actions">
          <button className="button" onClick={onClose}>
            Cancel
          </button>
        </div>
      </Sheet>
    );
  }
  if (!positions) {
    const [c1, c2] = phrase.split("\n");
    return (
      <Sheet title="Recovery Phrase C" onClose={onClose}>
        <p className="sheet-body warning">
          Write these 48 words down, labelled C1 and C2, and keep them apart from phrases A and B. They are shown only once. Losing phrase C loses every secure Compartment.
        </p>
        {[c1, c2].map((half, index) => (
          <section key={index} aria-labelledby={`phrase-c${index + 1}`}>
            <h3 id={`phrase-c${index + 1}`} className="phrase-half">
              C{index + 1}
            </h3>
            <ol className="phrase-words">
              {half.split(" ").map((word, i) => (
                <li key={i}>
                  <span className="number">{i + 1}</span>
                  {word}
                </li>
              ))}
            </ol>
          </section>
        ))}
        <div className="sheet-actions">
          <button className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" onClick={() => setPositions(pickPositions(48))}>
            I've written it down
          </button>
        </div>
      </Sheet>
    );
  }
  return (
    <CheckPhraseC
      session={session}
      positions={positions}
      onBack={() => setPositions(undefined)}
      onClose={onClose}
      onConfirmed={() => {
        setPhrase(undefined);
        client.invalidateQueries({ queryKey: ["status"] });
        onMade();
      }}
    />
  );
}

/** Three words of phrase C typed back; phrase C takes effect, open, when they match. */
function CheckPhraseC(props: { session: Session; positions: number[]; onConfirmed: () => void; onBack: () => void; onClose: () => void }) {
  const [words, setWords] = useState<Record<number, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const filled = props.positions.every((position) => words[position]?.trim());

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await props.session.call("POST", "/key-c/confirm", { words });
      props.onConfirmed();
    } catch (err) {
      setError(err instanceof GatewayError && err.status === 422 ? "A word doesn't match. Check what you wrote down, or go back to see phrase C again." : explain(err));
      setBusy(false);
    }
  }

  return (
    <Sheet title="Check phrase C" onClose={props.onClose}>
      <form className="name-form" onSubmit={submit}>
        <p className="quiet">Type these words from what you wrote down.</p>
        {props.positions.map((position) => (
          <div className="field" key={position}>
            <label htmlFor={`word-c-${position}`}>{place(position)}</label>
            <input
              id={`word-c-${position}`}
              value={words[position] ?? ""}
              onChange={(event) => setWords({ ...words, [position]: event.target.value })}
              autoComplete="off"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              aria-describedby={error ? "phrase-c-error" : undefined}
            />
          </div>
        ))}
        {error && (
          <p id="phrase-c-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={props.onBack}>
            Back
          </button>
          <button className="button primary" disabled={busy || !filled}>
            {busy ? "Checking…" : "Use phrase C"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

/** What went wrong opening with phrase C, in words. */
function openError(err: unknown): string {
  if (!(err instanceof GatewayError)) return explain(err);
  if (err.status === 422) return "Phrase C doesn't open them. Check it's the one labelled C, with C1 first.";
  if (err.status === 429) return `Too many wrong tries. Try again in ${err.retryAfter || "a few"} seconds.`;
  if (err.status === 400) {
    const half = /phrase (C[12])/.exec(err.message)?.[1];
    return half ? `Phrase ${half} has a word that isn't a Recovery Phrase word, or one out of order.` : "That isn't phrase C. It takes all 48 words, C1 then C2.";
  }
  return explain(err);
}

/** Opens every secure Compartment with phrase C, typed in one box. */
export function OpenSecure({ session, onOpened, onClose }: { session: Session; onOpened: () => void; onClose: () => void }) {
  const client = useQueryClient();
  const [phrase, setPhrase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const count = phrase.trim() ? phrase.trim().split(/\s+/).length : 0;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      await session.openSecure(phrase);
      setPhrase("");
      await Promise.all([client.invalidateQueries({ queryKey: ["status"] }), client.invalidateQueries({ queryKey: ["compartments"] })]);
      onOpened();
    } catch (err) {
      setError(openError(err));
      setBusy(false);
    }
  }

  return (
    <Sheet title="Open secure Compartments" onClose={onClose}>
      <form className="name-form" onSubmit={submit}>
        <label htmlFor="phrase-c">Recovery Phrase C</label>
        <textarea
          id="phrase-c"
          value={phrase}
          onChange={(event) => setPhrase(event.target.value)}
          rows={6}
          autoFocus
          autoComplete="off"
          autoCapitalize="none"
          autoCorrect="off"
          spellCheck={false}
          aria-describedby="phrase-c-count phrase-c-open-error"
          aria-invalid={!!error}
        />
        <p id="phrase-c-count" className="quiet">
          <span className="number">{count}</span> of 48 words, C1 then C2. They stay open until you close them or Lock.
        </p>
        {error && (
          <p id="phrase-c-open-error" className="error" role="alert">
            {error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={busy || count !== 48}>
            {busy ? "Opening…" : "Open"}
          </button>
        </div>
      </form>
    </Sheet>
  );
}
