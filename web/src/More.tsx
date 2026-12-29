// The More tab: the Gateway's state, the File Passwords set this session, the
// pinned fingerprints, Log out and, for the Owner, Lock.
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { status, type Session } from "./gateway";
import { KeptPasswords, type Kept } from "./Password";
import { useAsking } from "./Shared";
import { pinned } from "./pins";
import { Confirm, Fingerprint, explain, useNotice } from "./ui";
import { PasskeySection } from "./PasskeyUnlock";
import { PhraseBSection } from "./PhraseB";

export function More(props: { session: Session; onLocked: () => void; onLoggedOut: () => void; kept: Kept[]; onClearKept: () => void }) {
  const { session, onLocked, onLoggedOut } = props;
  const [locking, setLocking] = useState(false);
  const notice = useNotice();
  const gateway = useQuery({ queryKey: ["status"], queryFn: status, refetchInterval: 10_000 });
  const waiting = <span className="quiet">{gateway.isError ? `Can't ask: ${explain(gateway.error)}` : "Checking…"}</span>;
  const owner = session.role === "owner";
  const uploads = useAsking(session.in(), "drive", owner);

  return (
    <>
      <h1 className="section">Gateway</h1>
      <dl className="facts">
        <dt>State</dt>
        <dd>{gateway.data ? (gateway.data.state === "locked" ? "Locked" : "Unlocked") : waiting}</dd>
        {owner && (
          <>
            <dt>Storage</dt>
            <dd>{gateway.data?.storage ?? waiting}</dd>
            <dt>Index</dt>
            <dd>{gateway.data?.index ?? waiting}</dd>
            <dt>Mirror</dt>
            <dd>{gateway.data?.mirror ?? waiting}</dd>
            {gateway.data?.staging && (
              <>
                <dt>Staging</dt>
                <dd>{staged(gateway.data.staging)}</dd>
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

      {owner && gateway.data?.phrases === 1 && <PhraseBSection session={session} />}

      {owner && <PasskeySection session={session} />}

      {owner && (
        <>
          <h2 className="section">Uploads to the drive</h2>
          <div className="stack">
            <label className="check">
              <input type="checkbox" checked={uploads.always} disabled={!uploads.ready} onChange={uploads.toggle} />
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
        Compare these with what <code>keepsafe init</code> printed. A changed key is refused.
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
      <div className="stack">
        <button className="button wide" onClick={() => session.end().then(onLoggedOut)}>
          Log out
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
      {locking && (
        <Confirm
          title="Lock the Gateway?"
          body={`Every session ends and the Gateway forgets its keys. You'll need ${gateway.data?.phrases === 2 ? "both Recovery Phrases" : "your 24-word Recovery Phrase"}, or your passkey if Passkey Unlock is on, to Unlock it again.`}
          action="Lock"
          danger
          onConfirm={() => session.lock().then(onLocked, (err) => notice({ text: explain(err) }))}
          onClose={() => setLocking(false)}
        />
      )}
    </>
  );
}

/** Staging's row: the files not Stored yet and the disk they hold (#342). */
function staged({ files, bytes, cap }: { files: number; bytes: number; cap: number }): string {
  if (files === 0 && bytes === 0) return "All stored";
  // In the GB of staging_cap_gb, 2^30 bytes each, so the cap reads as configured.
  const gb = (n: number) => (n / 2 ** 30).toLocaleString(undefined, { maximumFractionDigits: 1 });
  const what = files === 0 ? "Uploads arriving" : `${files.toLocaleString()} ${files === 1 ? "file" : "files"} waiting`; // bytes held only by uploads in progress
  return `${what}, ${gb(bytes)} of ${gb(cap)} GB`;
}
