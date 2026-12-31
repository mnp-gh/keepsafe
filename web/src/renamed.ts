// The app was called Keepsafe until #185. Its localStorage keys moved from
// "keepsafe." to "obsignet.", so pinned fingerprints and a declined passkey
// offer carry across once instead of being asked again.

const OLD = "keepsafe.";
const NEW = "obsignet.";

/** Moves each old-named key to its new name, unless the new one is already set. */
export function carryOverOldKeys(storage: Storage = localStorage): void {
  try {
    const old = Array.from({ length: storage.length }, (_, i) => storage.key(i)).filter((k): k is string => k?.startsWith(OLD) ?? false);
    for (const key of old) {
      const renamed = NEW + key.slice(OLD.length);
      if (storage.getItem(renamed) === null) storage.setItem(renamed, storage.getItem(key)!);
      storage.removeItem(key);
    }
  } catch {
    // storage blocked: there is nothing to carry
  }
}
