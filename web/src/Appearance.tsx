import { useState } from "react";
import { chooseTheme, chosenTheme, type Theme } from "./theme";
import { Icon, Sheet } from "./ui";

const LABELS: Record<Theme, string> = { system: "System", light: "Light", dark: "Dark" };

const THEMES: { theme: Theme; reason: string }[] = [
  { theme: "system", reason: "Light or dark as this device is set." },
  { theme: "light", reason: "Always light." },
  { theme: "dark", reason: "Always dark." },
];

/** The Appearance row in More: it opens a sheet to choose this browser's Theme. */
export function AppearanceRow() {
  const [theme, setTheme] = useState(chosenTheme);
  const [choosing, setChoosing] = useState(false);
  const choose = (chosen: Theme) => {
    chooseTheme(chosen);
    setTheme(chosen);
    setChoosing(false);
  };
  return (
    <>
      <ul className="account-rows">
        <li>
          <button className="account-row" onClick={() => setChoosing(true)} aria-label="Appearance: choose light or dark">
            <span>Appearance</span>
            <span>{LABELS[theme]}</span>
            <Icon name="chevron" size={20} />
          </button>
        </li>
      </ul>
      {choosing && (
        <Sheet title="Appearance" onClose={() => setChoosing(false)}>
          <p className="sheet-body quiet">Remembered in this browser only.</p>
          <div className="sheet-list" role="radiogroup" aria-label="Appearance">
            {THEMES.map((each) => (
              <button key={each.theme} className="sheet-item" role="radio" aria-checked={each.theme === theme} onClick={() => choose(each.theme)}>
                <span className="sheet-text">
                  {LABELS[each.theme]}
                  <span className="sheet-reason">{each.reason}</span>
                </span>
                {each.theme === theme && <Icon name="check" size={20} />}
              </button>
            ))}
          </div>
        </Sheet>
      )}
    </>
  );
}
