// How many files this browser uploads at once (#323): a setting in More,
// kept in this browser only, from 1 to 8; 3 until changed.
const KEY = "keepsafe.uploads-at-once";
export const AT_ONCE = { min: 1, max: 8, default: 3 };

export function uploadsAtOnce(): number {
  const stored = Number(localStorage.getItem(KEY));
  return Number.isInteger(stored) && stored >= AT_ONCE.min && stored <= AT_ONCE.max ? stored : AT_ONCE.default;
}

export function setUploadsAtOnce(count: number) {
  localStorage.setItem(KEY, String(count));
}
