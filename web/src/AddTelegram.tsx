import { useState } from "react";
import type { AccountStep } from "./api";
import { GatewayError, type Session } from "./gateway";
import { useAddTelegram } from "./queries";
import { Sheet, explain, useNotice } from "./ui";

type Step = "phone" | "code" | "password";

const statusOf = (err: unknown) => (err instanceof GatewayError ? err.status : 0);

function firstFree(taken: string[]) {
  let n = 2;
  while (taken.includes(`telegram-${n}`)) n++;
  return `telegram-${n}`;
}

function useTelegramSignIn(session: Session, taken: string[], onClose: () => void) {
  const [id, setId] = useState(() => firstFree(taken));
  const [phone, setPhone] = useState("");
  const [answer, setAnswer] = useState("");
  const [token, setToken] = useState("");
  const [step, setStep] = useState<Step>("phone");
  const [error, setError] = useState("");
  const notice = useNotice();
  const adding = useAddTelegram(session);
  const failed = (err: unknown) => {
    const status = statusOf(err);
    if (step === "phone") return setError(status === 409 ? `${id} is taken: an account ID is never used twice. Choose another.` : explain(err));
    if (status === 422) return setError(step === "code" ? "That code is wrong. Check it and type it again." : "That password is wrong. Type it again.");
    setStep("phone");
    setAnswer("");
    if (status === 409 && err instanceof Error) return setError(err.message);
    setError(status === 400 ? "The sign-in ran out of time. Send a new code." : explain(err));
  };
  const next = (result: AccountStep) => {
    setAnswer("");
    if (result.token) return (setToken(result.token), setStep("code"));
    if (result.password) return setStep("password");
    notice({ text: `${result.id ?? id} added` });
    onClose();
  };
  const submit = (event: React.FormEvent) => {
    event.preventDefault();
    setError("");
    if (step === "phone") {
      if (!/^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/.test(id)) return setError("Use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit.");
      return void adding.start.mutateAsync({ id, phone }).then(next, failed);
    }
    if (step === "code") return void adding.code.mutateAsync({ token, code: answer }).then(next, failed);
    void adding.password.mutateAsync({ token, password: answer }).then(next, failed);
  };
  const edit = (set: (value: string) => void) => (value: string) => (set(value), setError(""));
  const working = adding.start.isPending || adding.code.isPending || adding.password.isPending;
  const ready = step === "phone" ? id !== "" && phone.trim() !== "" : answer !== "";
  return { id, phone, answer, step, error, working, ready, submit, setId: edit(setId), setPhone: edit(setPhone), setAnswer: edit(setAnswer) };
}

/** Adds a Telegram account in steps (#544): its ID and phone number, then the code Telegram sends, then its two-step password if it has one. */
export function AddTelegramSheet({ session, taken, onClose }: { session: Session; taken: string[]; onClose: () => void }) {
  const signIn = useTelegramSignIn(session, taken, onClose);
  const action = signIn.step === "phone" ? (signIn.working ? "Sending code…" : "Send code") : signIn.working ? "Signing in…" : "Sign in";
  return (
    <Sheet title="Add Telegram" onClose={onClose}>
      <form className="name-form" onSubmit={signIn.submit}>
        <StepFields signIn={signIn} />
        {signIn.error && (
          <p id="telegram-error" className="error" role="alert">
            {signIn.error}
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button" onClick={onClose}>
            Cancel
          </button>
          <button className="button primary" disabled={signIn.working || !signIn.ready}>
            {action}
          </button>
        </div>
      </form>
    </Sheet>
  );
}

function StepFields({ signIn }: { signIn: ReturnType<typeof useTelegramSignIn> }) {
  if (signIn.step === "code") {
    return (
      <>
        <label htmlFor="telegram-code">Code</label>
        <input id="telegram-code" key="code" value={signIn.answer} onChange={(event) => signIn.setAnswer(event.target.value.trim())} autoFocus inputMode="numeric" autoComplete="one-time-code" aria-describedby="telegram-code-note telegram-error" />
        <p id="telegram-code-note" className="quiet">
          Telegram sent it to {signIn.phone}, in its Telegram app or by text message.
        </p>
      </>
    );
  }
  if (signIn.step === "password") {
    return (
      <>
        <label htmlFor="telegram-password">Two-step password</label>
        <input id="telegram-password" key="password" type="password" value={signIn.answer} onChange={(event) => signIn.setAnswer(event.target.value)} autoFocus autoComplete="current-password" aria-describedby="telegram-password-note telegram-error" />
        <p id="telegram-password-note" className="quiet">
          This Telegram account has a password of its own. Obsignet signs in with it once and doesn't keep it.
        </p>
      </>
    );
  }
  return (
    <>
      <label htmlFor="telegram-id">Account ID</label>
      <input id="telegram-id" value={signIn.id} onChange={(event) => signIn.setId(event.target.value.trim())} autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="telegram-id-note telegram-error" />
      <p id="telegram-id-note" className="quiet">
        Names this account here and starts the titles of its channels in Telegram. It can't be changed later.
      </p>
      <label htmlFor="telegram-phone">Phone number</label>
      <input id="telegram-phone" type="tel" value={signIn.phone} onChange={(event) => signIn.setPhone(event.target.value)} autoComplete="tel" placeholder="+44 7700 900123" aria-describedby="telegram-phone-note telegram-error" />
      <p id="telegram-phone-note" className="quiet">
        The Telegram account's, with its country code. Next, Telegram sends it a code.
      </p>
    </>
  );
}
