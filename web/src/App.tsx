// The app's states: loading, a pin to confirm or a changed pin, Locked
// (the Unlock screen) and Unlocked (the drive).
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useState } from "react";
import { Drive } from "./Drive";
import * as gateway from "./gateway";
import { NoUserIDError, OldRecordError, browserSupportsPasskeys, openPhrase, type PasskeyRecord } from "./passkey";
import { offerWanted } from "./PasskeyUnlock";
import { checkPin, pin, pinned, type PinnedKey } from "./pins";
import { Fingerprint, Header } from "./ui";

type State =
  | { name: "loading" }
  | { name: "failed"; message: string }
  | { name: "logged-out" }
  | { name: "ask-owner"; locked: boolean } // signed in as someone with nothing to open (ADR-0010)
  | { name: "confirm-pin"; key: PinnedKey; fingerprint: string; keyBytes: Uint8Array<ArrayBuffer> }
  | { name: "pin-changed"; key: PinnedKey; pinned: string; fingerprint: string }
  | { name: "locked"; phrases: 1 | 2; unlockKey: Uint8Array<ArrayBuffer>; passkey: PasskeyRecord | null }
  | { name: "unlocked"; session: gateway.Session };

const keyNames: Record<PinnedKey, string> = { transport: "transport key", unlock: "Unlock Key" };

export function App() {
  const [basics, setBasics] = useState<gateway.Basics>();
  const [state, setState] = useState<State>({ name: "loading" });
  const [offer, setOffer] = useState<string>(); // the phrase just typed, while Passkey Unlock is offered

  // Reads the Gateway's state and checks the key it needs against its pin.
  const start = useCallback(async (basics: gateway.Basics, confirmed?: PinnedKey) => {
    setState({ name: "loading" });
    try {
      const status = await gateway.status();
      const locked = status.state === "locked";
      // Only the Owner Unlocks, and while Locked nobody is a Guest yet.
      if (basics.role === "none" || (locked && basics.role !== "owner")) return setState({ name: "ask-owner", locked });
      const key: PinnedKey = locked ? "unlock" : "transport";
      const keyBytes = await (locked ? gateway.unlockKey() : gateway.transportKey());
      const fingerprint = await basics.crypto.fingerprint(keyBytes);
      if (confirmed === key) pin(key, fingerprint);
      const check = checkPin(key, fingerprint);
      if (check === "first-use") return setState({ name: "confirm-pin", key, fingerprint, keyBytes });
      if (check === "changed") return setState({ name: "pin-changed", key, fingerprint, pinned: pinned(key) ?? "" });
      if (locked) return setState({ name: "locked", phrases: status.phrases, unlockKey: keyBytes, passkey: await gateway.unlockPasskey().catch(() => null) });
      const session = new gateway.Session(basics, keyBytes);
      await session.open();
      setState({ name: "unlocked", session });
    } catch (err) {
      if (err instanceof gateway.GatewayError && err.locked) return start(basics);
      setState({ name: "failed", message: err instanceof gateway.GatewayError && err.status === 403 ? "This browser isn't signed in as the Owner or a Guest." : String((err as Error).message ?? err) });
    }
  }, []);

  useEffect(() => {
    gateway.basics().then((basics) => (setBasics(basics), start(basics)), (err) => setState({ name: "failed", message: String(err.message ?? err) }));
  }, [start]);

  const restart = useCallback(() => basics && start(basics), [basics, start]);
  const loggedOut = useCallback(() => setState({ name: "logged-out" }), []);
  const locked = state.name === "locked" || (state.name === "confirm-pin" && state.key === "unlock") || (state.name === "ask-owner" && state.locked);
  return (
    <div className={locked ? "app locked" : "app"}>
      {state.name === "loading" && <Splash />}
      {state.name === "failed" && (
        <Notice title="Can't reach the Gateway" action={basics && { label: "Try again", run: () => start(basics) }}>
          {state.message}
        </Notice>
      )}
      {state.name === "confirm-pin" && (
        <ConfirmPin
          name={keyNames[state.key]}
          fingerprint={state.fingerprint}
          onConfirm={() => start(basics!, state.key)}
          onRefuse={() => setState({ name: "failed", message: `You said the ${keyNames[state.key]} fingerprint doesn't match. Nothing was sent. Compare with the output of keepsafe init on the Gateway before going on.` })}
        />
      )}
      {state.name === "pin-changed" && (
        <Notice title={`The ${keyNames[state.key]} changed`}>
          This browser pinned <Fingerprint value={state.pinned} /> but the Gateway now shows <Fingerprint value={state.fingerprint} />. Keepsafe won't send anything to it. If you rotated the
          key yourself, or added Recovery Phrase B since this browser last connected, clear this site's data to pin the new one; otherwise someone may be between you and the Gateway.
        </Notice>
      )}
      {state.name === "locked" && (
        <Unlock
          basics={basics!}
          phrases={state.phrases}
          unlockKey={state.unlockKey}
          passkey={state.passkey}
          onUnlocked={(typed) => {
            if (typed && !state.passkey && browserSupportsPasskeys() && offerWanted()) setOffer(typed);
            start(basics!);
          }}
        />
      )}
      {state.name === "logged-out" && (
        <Notice title="You're logged out" action={{ label: "Open Keepsafe", run: () => start(basics!) }}>
          This browser's session has ended. The Gateway is still Unlocked.
        </Notice>
      )}
      {state.name === "ask-owner" &&
        (state.locked ? (
          <Notice title="Keepsafe is locked" locked action={{ label: "Reload", run: () => location.reload() }}>
            Ask the Owner to unlock it, then reload this page.
          </Notice>
        ) : (
          <Notice title="Nothing is shared with you yet" action={{ label: "Reload", run: () => location.reload() }}>
            Nothing is shared with {basics!.identity} yet. Ask the Owner to share a Compartment with this address.
          </Notice>
        ))}
      {state.name === "unlocked" && <Unlocked session={state.session} onLocked={restart} onLoggedOut={loggedOut} offer={offer} onOffered={() => setOffer(undefined)} />}
    </div>
  );
}

function Unlocked(props: { session: gateway.Session; onLocked: () => void; onLoggedOut: () => void; offer?: string; onOffered: () => void }) {
  const { session, onLocked, onLoggedOut } = props;
  // Any 423 means the Gateway Locked under us: back to the Unlock screen.
  const client = useMemo(() => {
    const onError = (err: unknown) => err instanceof gateway.GatewayError && err.locked && onLocked();
    return new QueryClient({
      queryCache: new QueryCache({ onError }),
      mutationCache: new MutationCache({ onError }),
      defaultOptions: {
        queries: {
          retry: (count, err) => err instanceof gateway.GatewayError && err.status === 503 && count < 20,
          retryDelay: (_, err) => ((err as gateway.GatewayError).retryAfter || 5) * 1000,
        },
      },
    });
  }, [onLocked]);
  return (
    <QueryClientProvider client={client}>
      <Drive session={session} onLocked={onLocked} onLoggedOut={onLoggedOut} offer={props.offer} onOffered={props.onOffered} />
    </QueryClientProvider>
  );
}


function Splash() {
  return (
    <>
      <Header />
      <main className="page" aria-busy="true">
        <p className="quiet">Connecting to the Gateway…</p>
      </main>
    </>
  );
}

function Notice({ title, children, action, locked }: { title: string; children: React.ReactNode; action?: { label: string; run: () => void }; locked?: boolean }) {
  return (
    <>
      <Header locked={locked} />
      <main className="page form">
        <h1>{title}</h1>
        <p>{children}</p>
        {action && (
          <button className="button primary" onClick={action.run}>
            {action.label}
          </button>
        )}
      </main>
    </>
  );
}


function ConfirmPin({ name, fingerprint, onConfirm, onRefuse }: { name: string; fingerprint: string; onConfirm: () => void; onRefuse: () => void }) {
  return (
    <>
      <Header locked={name === keyNames.unlock} />
      <main className="page form">
        <h1>Check the Gateway's {name}</h1>
        <p>
          This browser hasn't met this Gateway before. Compare this fingerprint with the one <code>keepsafe init</code> printed:
        </p>
        <Fingerprint value={fingerprint} />
        <p className="quiet">Once you confirm, this browser remembers it and refuses any other.</p>
        <div className="actions">
          <button className="button" onClick={onRefuse}>
            They differ
          </button>
          <button className="button primary" onClick={onConfirm}>
            They match
          </button>
        </div>
      </main>
    </>
  );
}

// Each field of the Unlock form: one Recovery Phrase, or A and B on a two-root drive (#246).
const phraseNames = { 1: [""], 2: ["A", "B"] };

function Unlock(props: { basics: gateway.Basics; phrases: 1 | 2; unlockKey: Uint8Array<ArrayBuffer>; passkey: PasskeyRecord | null; onUnlocked: (typed?: string) => void }) {
  const { basics, unlockKey, passkey, onUnlocked } = props;
  const names = phraseNames[props.phrases];
  const [typing, setTyping] = useState(!passkey);
  const [phrases, setPhrases] = useState(names.map(() => ""));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [wrong, setWrong] = useState(""); // the phrase the Gateway named as wrong, A or B
  const counts = phrases.map((phrase) => (phrase.trim() ? phrase.trim().split(/\s+/).length : 0));

  // Unlocks with phrase, typed or opened by the passkey, and says what went wrong.
  async function unlockWith(phraseFrom: () => Promise<string>, typed: boolean) {
    setBusy(true);
    setError("");
    setWrong("");
    try {
      const opened = gateway.normalizePhrase(await phraseFrom());
      await gateway.unlock(basics, unlockKey, opened);
      setPhrases(names.map(() => ""));
      onUnlocked(typed ? opened : undefined);
    } catch (err) {
      const status = (err as gateway.GatewayError).status;
      const name = err instanceof DOMException ? err.name : "";
      const which = status === 401 && typed ? (/ ([AB])$/.exec((err as Error).message)?.[1] ?? "") : "";
      setWrong(which);
      setError(
        err instanceof OldRecordError || err instanceof NoUserIDError
          ? `${err.message.replace(/ Set it up again in More\.$/, "")} Use your Recovery Phrase, then set up the passkey again in More.`
          : name === "NotAllowedError"
            ? "The passkey wasn't used. Try again, or use your Recovery Phrase."
            : (!typed && !(err instanceof gateway.GatewayError)) || (status === 401 && !typed)
              ? "This passkey doesn't open the saved Recovery Phrase. Use your Recovery Phrase, then set up the passkey again in More."
              : status === 401
                ? which
                  ? `Recovery Phrase ${which} doesn't open this drive. Check it's the one labelled ${which}.`
                  : "That Recovery Phrase doesn't open this drive."
                : status === 400
                  ? "That isn't a valid Recovery Phrase. Check each word and their order."
                  : status === 429
                    ? `Too many tries. Wait ${(err as gateway.GatewayError).retryAfter} seconds.`
                    : status === 409
                      ? "The Gateway is already Unlocked."
                      : status === 503
                        ? "The Gateway isn't set up yet. Run keepsafe init on it first."
                        : String((err as Error).message),
      );
      if (status === 409) onUnlocked();
    } finally {
      setBusy(false);
    }
  }

  function submit(event: React.FormEvent) {
    event.preventDefault();
    unlockWith(async () => phrases.map(gateway.normalizePhrase).join("\n"), true);
  }

  return (
    <>
      <Header locked />
      <main className="page form">
        <h1>Unlock the Gateway</h1>
        {!typing && passkey ? (
          <>
            <p>It restarted, so it holds no keys. Your passkey opens your Recovery Phrase in this browser; it is sealed to the pinned Unlock Key before it is sent.</p>
            {error && (
              <p className="error" role="alert">
                {error}
              </p>
            )}
            <button className="button primary" disabled={busy} onClick={() => unlockWith(() => openPhrase(basics.crypto, passkey, basics.identity, unlockKey), false)}>
              {busy ? "Unlocking…" : "Unlock with passkey"}
            </button>
            <button className="link" onClick={() => (setTyping(true), setError(""))}>
              Use your Recovery Phrase instead
            </button>
          </>
        ) : (
          <>
            <p>
              It restarted, so it holds no keys. Enter your {names.length === 2 ? "two 24-word Recovery Phrases, A and B" : "24-word Recovery Phrase"}; {names.length === 2 ? "they are" : "it is"} sealed in this
              browser to the pinned Unlock Key before {names.length === 2 ? "they are" : "it is"} sent.
            </p>
            <form onSubmit={submit}>
              {names.map((name, index) => (
                <div className="field" key={name}>
                  <label htmlFor={`phrase${name}`}>Recovery Phrase{name && ` ${name}`}</label>
                  <textarea
                    id={`phrase${name}`}
                    value={phrases[index]}
                    onChange={(event) => setPhrases(phrases.map((phrase, other) => (other === index ? event.target.value : phrase)))}
                    rows={4}
                    autoComplete="off"
                    autoCapitalize="none"
                    autoCorrect="off"
                    spellCheck={false}
                    aria-describedby={`phrase${name}-count phrase-error`}
                    aria-invalid={!!error && (!wrong || wrong === name)}
                  />
                  <p id={`phrase${name}-count`} className="quiet">
                    <span className="number">{counts[index]}</span> of 24 words
                  </p>
                </div>
              ))}
              {error && (
                <p id="phrase-error" className="error" role="alert">
                  {error}
                </p>
              )}
              <button className="button primary" disabled={busy || counts.some((count) => count !== 24)}>
                {busy ? "Unlocking…" : "Unlock"}
              </button>
            </form>
          </>
        )}
      </main>
    </>
  );
}

