import { useState } from "react";
import type { Source } from "./crypto/obsignet";
import type { Session } from "./gateway";
import type { Kept, PasswordQuestion } from "./Password";
import { plaintext, unlockFile, type Stored } from "./protection";
import { useNotice } from "./ui";

/**
 * File Passwords on screen: the question waiting for one, and those set this
 * session, newest first, gone on Lock or reload.
 */
export function usePasswords(here: Session) {
  const [password, setPassword] = useState<PasswordQuestion | null>(null);
  const [kept, setKept] = useState<Kept[]>([]);
  const [seeingKept, setSeeingKept] = useState(false);
  const notice = useNotice();

  function keep(names: string[], given: string, copied: Promise<void>) {
    setKept((earlier) => [...names.map((name) => ({ name, password: given })), ...earlier]);
    const action = { label: "See list", run: () => setSeeingKept(true) };
    copied.then(
      () => notice({ text: "Your File Password is in the clipboard. Save it somewhere safe.", action }),
      () => notice({ text: "Couldn't copy your File Password. Write it down now: it can't be recovered.", action }),
    );
  }

  const askPassword = (kind: PasswordQuestion["kind"], name: string, wrong = false, skipAll?: () => void) =>
    new Promise<string | null>((resolve) =>
      setPassword({
        kind,
        name,
        wrong,
        answer: (given, copied) => {
          setPassword(null);
          if (given && copied) keep([name], given, copied);
          resolve(given);
        },
        skipAll: skipAll && (() => (setPassword(null), skipAll(), resolve(null))),
      }),
    );

  async function readable(stored: Stored, isProtected: boolean, name: string, skipAll?: () => void): Promise<Source | null> {
    if (!isProtected) return plaintext(here, stored);
    const protection = await unlockFile(here, stored, (wrong) => askPassword("open", name, wrong, skipAll));
    return protection && plaintext(here, stored, protection);
  }

  return { password, kept, setKept, seeingKept, setSeeingKept, keep, askPassword, readable };
}

/** The File Passwords on screen, as usePasswords gives them. */
export type Passwords = ReturnType<typeof usePasswords>;
