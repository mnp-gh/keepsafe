// The File Password sheet: setting one (once, with the warning, then copied
// to the clipboard) or entering one to open a protected file.
import { useState } from "react";
import { MIN_FILE_PASSWORD, generateFilePassword } from "./crypto/keepsafe";
import { Sheet } from "./ui";

export interface PasswordQuestion {
  kind: "set" | "open";
  name: string; // what it is for: a file name, or "these files"
  wrong?: boolean; // the last try didn't open the file
  /** copied settles once a set password is in the clipboard, or fails if it couldn't be copied. */
  answer: (password: string | null, copied?: Promise<void>) => void;
}

export function PasswordSheet({ question }: { question: PasswordQuestion }) {
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState(false);
  const setting = question.kind === "set";
  const short = [...password].length < MIN_FILE_PASSWORD;

  function submit(event: React.FormEvent) {
    event.preventDefault();
    // Within the tap, so the browser allows it.
    const copied = setting ? (navigator.clipboard?.writeText(password) ?? Promise.reject(new Error("no clipboard"))) : undefined;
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
      </form>
    </Sheet>
  );
}
