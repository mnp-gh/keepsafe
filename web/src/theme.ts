/** How this browser draws the app: as the device does, or always light or dark. */
export type Theme = "system" | "light" | "dark";

const KEY = "obsignet.theme";

/** The Theme this browser chose, System until it chooses. */
export function chosenTheme(): Theme {
  try {
    const chosen = localStorage.getItem(KEY);
    return chosen === "light" || chosen === "dark" ? chosen : "system";
  } catch {
    return "system";
  }
}

/** Remembers theme in this browser; public/theme.js redraws the page in it. */
export function chooseTheme(theme: Theme): void {
  try {
    localStorage.setItem(KEY, theme);
  } catch {
    return;
  }
  dispatchEvent(new StorageEvent("storage", { key: KEY }));
}
