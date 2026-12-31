// The File Password sheet: setting one (once, with the warning, then copied
// to the clipboard) or entering one to open a protected file; and the list of
// those set this session, since a phone's clipboard may keep only the last.
import { useRef, useState } from "react";
import { MIN_FILE_PASSWORD, generateFilePassword } from "./crypto/obsignet";
import { Confirm, Icon, Sheet } from "./ui";

/** A File Password set this session, with the file it protects. */
export interface Kept {
  name: string;
  password: string;
}

/** What is copied for kept passwords: one line per file. */
const lines = (kept: Kept[]) => kept.map(({ name, password }) => `file name: ${name}, pwd: ${password}`).join("\n");

/** Copies kept passwords; call it within a tap, so the browser allows it. */
export const copyKept = (kept: Kept[]) => navigator.clipboard?.writeText(lines(kept)) ?? Promise.reject(new Error("no clipboard"));

export interface PasswordQuestion {
  kind: "set" | "open";
  name: string; // what it is for: a file name, or "these files"
  wrong?: boolean; // the last try didn't open the file
  /** copied settles once a set password is in the clipboard, or fails if it couldn't be copied. */
  answer: (password: string | null, copied?: Promise<void>) => void;
  /** Offered while downloading a folder: leaves out every protected file still to come (#332). */
  skipAll?: () => void;
}

export function PasswordSheet({ question }: { question: PasswordQuestion }) {
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState(false);
  const setting = question.kind === "set";
  const short = [...password].length < MIN_FILE_PASSWORD;

  function submit(event: React.FormEvent) {
    event.preventDefault();
    // Within the tap, so the browser allows it.
    const copied = setting ? copyKept([{ name: question.name, password }]) : undefined;
    question.answer(password, copied);
  }

  return (
    <Sheet title={setting ? `File Password for ${question.name}` : `Open ${question.name}`} onClose={() => question.answer(null)}>
      <form className="name-form" onSubmit={submit}>
        {setting && (
          <p className="sheet-body warning">A forgotten File Password can't be recovered, not even with your Recovery Phrase.</p>
        )}
        <label htmlFor="file-password">{setting ? "New File Password" : "File Password"}</label>
        <div className="password-field">
          <input
            id="file-password"
            type={shown ? "text" : "password"}
            value={password}
            onChange={(event) => setPassword(event.target.value)}
            autoFocus
            autoComplete={setting ? "new-password" : "current-password"}
            aria-invalid={question.wrong}
            aria-describedby="file-password-note"
          />
          <button type="button" className="button small" aria-pressed={shown} onClick={() => setShown(!shown)}>
            {shown ? "Hide" : "Show"}
          </button>
        </div>
        {setting && (
          <button type="button" className="button small generate" onClick={() => (setPassword(generateFilePassword()), setShown(true))}>
            Generate
          </button>
        )}
        <p id="file-password-note" className={question.wrong ? "error" : "quiet"} role={question.wrong ? "alert" : undefined}>
          {question.wrong
            ? "That File Password doesn't open this file."
            : setting
              ? `At least ${MIN_FILE_PASSWORD} characters. It's copied to your clipboard when you set it.`
              : "Passwords you enter are remembered until you close this tab."}
        </p>
        <div className="sheet-actions">
          <button type="button" className="button" onClick={() => question.answer(null)}>
            Cancel
          </button>
          <button className="button primary" disabled={setting ? short : !password}>
            {setting ? "Set File Password" : "Open"}
          </button>
        </div>
        {question.skipAll && (
          <button type="button" className="link skip-protection" onClick={question.skipAll}>
            Skip all protected files
          </button>
        )}
      </form>
    </Sheet>
  );
}

/**
 * The last step of every upload or camera batch: what is about to go up,
 * and its File Password. Where the space asks always (required), the
 * password is asked for and skipping it is a separate, quieter choice that
 * asks once more, so no file goes up unprotected by mistake; elsewhere it
 * is offered. Nothing has left the browser before this.
 */
export function UploadSheet(props: {
  names: string[]; // the files to upload: those not already here, once checked
  /** How many picked files are already here, same name and size, so left out; null while that's checked. */
  already: number | null;
  where: string;
  required: boolean;
  onUpload: (password: string | null, copied?: Promise<void>) => void;
  onCancel: () => void;
}) {
  const { names, already, where, required, onUpload, onCancel } = props;
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState(false);
  const [skipping, setSkipping] = useState(false);
  const [offered, setOffered] = useState(false); // optional: the password fields are open
  const asking = required || offered;
  const field = useRef<HTMLInputElement>(null);
  const ready = [...password].length >= MIN_FILE_PASSWORD;
  const count = names.length === 1 ? "1 file" : `${names.length.toLocaleString()} files`;
  const listed = names.length > 4 ? `${names.slice(0, 3).join(" · ")} and ${names.length - 3} more` : names.join(" · ");

  function protect(event: React.FormEvent) {
    event.preventDefault();
    if (!asking) return onUpload(null);
    if (!ready) return;
    // Within the tap, so the browser allows it.
    onUpload(password, copyKept(names.map((name) => ({ name, password }))));
  }

  if (already !== null && already > 0 && names.length === 0)
    return (
      <Sheet title={already === 1 ? `It's already in ${where}` : `All ${already.toLocaleString()} are already in ${where}`} onClose={onCancel}>
        <p className="sheet-body">{already === 1 ? "A file with the same name and size is here." : "Files with the same names and sizes are here."} Nothing to upload.</p>
        <div className="sheet-actions">
          <button className="button primary" onClick={onCancel}>
            Done
          </button>
        </div>
      </Sheet>
    );

  if (skipping)
    return (
      <Sheet title="Upload without a File Password?" onClose={onCancel}>
        <p className="sheet-body">
          {names.length === 1 ? "This file won't have" : `These ${names.length} files won't have`} a File Password. They are still encrypted, but anyone who can open Obsignet can open them.
        </p>
        <div className="sheet-actions">
          <button className="button" onClick={() => setSkipping(false)}>
            Back
          </button>
          <button className="button primary" onClick={() => onUpload(null)}>
            Upload anyway
          </button>
        </div>
      </Sheet>
    );

  return (
    <Sheet title={`Upload ${count} to ${where}`} onClose={onCancel}>
      <p className="sheet-body quiet upload-names">{listed}</p>
      {already !== 0 && (
        <p className="sheet-body quiet" aria-live="polite">
          {already === null ? "Checking what's already here…" : `${already.toLocaleString()} already here with the same name and size ${already === 1 ? "is" : "are"} skipped.`}
        </p>
      )}
      <form className="name-form" onSubmit={protect}>
        {asking && (
          <>
            <label htmlFor="batch-password">File Password</label>
            <div className="password-field">
              <input
                id="batch-password"
                ref={field}
                type={shown ? "text" : "password"}
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                autoComplete="new-password"
                aria-describedby="batch-password-note batch-protection"
              />
              <button type="button" className="button small" aria-pressed={shown} onClick={() => setShown(!shown)}>
                {shown ? "Hide" : "Show"}
              </button>
            </div>
            <button type="button" className="button small generate" onClick={() => (setPassword(generateFilePassword()), setShown(true))}>
              Generate
            </button>
            <p id="batch-password-note" className="quiet">
              At least {MIN_FILE_PASSWORD} characters, for every file here. It's copied to your clipboard, and a forgotten one can't be recovered, not even with your Recovery Phrase.
            </p>
          </>
        )}
        <p id="batch-protection" className="protection" aria-live="polite">
          {ready ? (
            <span className="protection-on">
              <Icon name="lock" size={16} />
              Protected with a File Password
            </span>
          ) : (
            <span className="protection-off">
              Not protected by a File Password
              {!asking && (
                <button type="button" className="link" onClick={() => (setOffered(true), setTimeout(() => field.current?.focus()))}>
                  Protect
                </button>
              )}
            </span>
          )}
        </p>
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onCancel}>
            Cancel
          </button>
          <button className="button primary" disabled={already === null || (asking && !ready)}>
            Upload {names.length === 1 ? "" : `${names.length.toLocaleString()} `}
            {asking ? "protected" : ""}
          </button>
        </div>
        {required && (
          <button type="button" className="link skip-protection" onClick={() => setSkipping(true)}>
            Upload without a File Password
          </button>
        )}
        {offered && !required && (
          <button type="button" className="link skip-protection" onClick={() => (setOffered(false), setPassword(""))}>
            Don't add a File Password
          </button>
        )}
      </form>
    </Sheet>
  );
}

/** The File Passwords set this session, newest first: copy one, copy all, or clear them. */
export function KeptPasswords({ kept, onClear }: { kept: Kept[]; onClear: () => void }) {
  const [copied, setCopied] = useState<number | "all" | null>(null);
  const [clearing, setClearing] = useState(false);
  const copy = (which: number | "all") =>
    copyKept(which === "all" ? kept : [kept[which]]).then(
      () => (setCopied(which), setTimeout(() => setCopied((now) => (now === which ? null : now)), 2000)),
      () => {},
    );
  return (
    <>
      <ul className="kept">
        {kept.map(({ name }, i) => (
          <li key={i}>
            <span className="kept-name">{name}</span>
            <button className="button small" aria-label={`Copy the File Password for ${name}`} onClick={() => copy(i)}>
              {copied === i ? "Copied" : "Copy"}
            </button>
          </li>
        ))}
      </ul>
      <div className="actions kept-actions">
        <button className="button" onClick={() => setClearing(true)}>
          Clear
        </button>
        <button className="button primary" onClick={() => copy("all")}>
          {copied === "all" ? "Copied" : "Copy all"}
        </button>
      </div>
      {clearing && (
        <Confirm
          title="Clear the list?"
          body="Passwords you haven't saved elsewhere can't be recovered."
          action="Clear"
          danger
          onConfirm={onClear}
          onClose={() => setClearing(false)}
        />
      )}
    </>
  );
}
