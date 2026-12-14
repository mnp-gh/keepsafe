// The Gateway's key fingerprints, pinned in localStorage on first use; a
// changed one is a hard error (ADR-0006, ADR-0008). Clearing site data drops
// the pins, so the next visit is a first use again.

export type PinnedKey = "transport" | "unlock";

/** How a fingerprint compares with the one pinned for its key. */
export type PinCheck = "match" | "first-use" | "changed";

const storageKey = (key: PinnedKey) => `keepsafe.pin.${key}`;

/** The fingerprint pinned for key, if any. */
export function pinned(key: PinnedKey): string | null {
  try {
    return localStorage.getItem(storageKey(key));
  } catch {
    return null; // storage blocked: every visit is a first use
  }
}

export function checkPin(key: PinnedKey, fingerprint: string): PinCheck {
  const was = pinned(key);
  if (was === null) return "first-use";
  return was === fingerprint ? "match" : "changed";
}

export function pin(key: PinnedKey, fingerprint: string): void {
  try {
    localStorage.setItem(storageKey(key), fingerprint);
  } catch {
    // storage blocked: the Owner confirms again next visit
  }
}
