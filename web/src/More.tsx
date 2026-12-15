// The More tab: the Gateway's state, the pinned fingerprints, Log out and Lock.
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { status, type Session } from "./gateway";
import { pinned } from "./pins";
import { Confirm, Fingerprint, explain, useNotice } from "./ui";

export function More({ session, onLocked, onLoggedOut }: { session: Session; onLocked: () => void; onLoggedOut: () => void }) {
  const [locking, setLocking] = useState(false);
  const notice = useNotice();
  const gateway = useQuery({ queryKey: ["status"], queryFn: status, refetchInterval: 10_000 });
  const waiting = <span className="quiet">{gateway.isError ? `Can't ask: ${explain(gateway.error)}` : "Checking…"}</span>;

  return (
    <>
      <h1 className="section">Gateway</h1>
      <dl className="facts">
        <dt>State</dt>
        <dd>{gateway.data ? (gateway.data.state === "locked" ? "Locked" : "Unlocked") : waiting}</dd>
        <dt>Storage</dt>
        <dd>{gateway.data?.storage ?? waiting}</dd>
        <dt>Index</dt>
        <dd>{gateway.data?.index ?? waiting}</dd>
        <dt>Mirror</dt>
        <dd>{gateway.data?.mirror ?? waiting}</dd>
      </dl>

      <h2 className="section">Pinned fingerprints</h2>
      <p className="quiet">
        Compare these with what <code>keepsafe init</code> printed. A changed key is refused.
      </p>
      <dl className="facts">
        <dt>Transport key</dt>
        <dd>{pinned("transport") ? <Fingerprint value={pinned("transport")!} /> : "Not pinned yet"}</dd>
        <dt>Unlock Key</dt>
        <dd>{pinned("unlock") ? <Fingerprint value={pinned("unlock")!} /> : "Pinned the next time you Unlock"}</dd>
      </dl>

      <h2 className="section">This browser</h2>
      <div className="stack">
        <button className="button wide" onClick={() => session.end().then(onLoggedOut)}>
          Log out
        </button>
        <p className="quiet">Ends this browser's session. The Gateway stays Unlocked.</p>
        <button className="button danger wide" onClick={() => setLocking(true)}>
          Lock the Gateway
        </button>
        <p className="quiet">Ends every session and wipes the keys from the Gateway.</p>
      </div>
      {locking && (
        <Confirm
          title="Lock the Gateway?"
          body="Every session ends and the Gateway forgets its keys. You'll need your 24-word Recovery Phrase to Unlock it again."
          action="Lock"
          danger
          onConfirm={() => session.lock().then(onLocked, (err) => notice({ text: explain(err) }))}
          onClose={() => setLocking(false)}
        />
      )}
    </>
  );
}
