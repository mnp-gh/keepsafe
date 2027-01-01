import { useState } from "react";
import type { ClashQuestion } from "./batch";
import type { OnClash } from "./gateway";
import { Sheet } from "./ui";

const clashWords: Record<OnClash, string> = { "": "", replace: "Replace", keep_both: "Keep Both", skip: "Skip" };

export function ClashPrompt({ question }: { question: ClashQuestion }) {
  const [all, setAll] = useState(false);
  return (
    <Sheet title="Name already used" onClose={() => question.answer(null, false)}>
      <p className="sheet-body">
        Something called <b>{question.name}</b> is already here.
        {question.choices.includes("replace") && " Replace keeps the old one as a Version for 30 days."}
      </p>
      {question.remaining > 0 && (
        <label className="check">
          <input type="checkbox" checked={all} onChange={(event) => setAll(event.target.checked)} />
          Apply to the remaining <span className="number">{question.remaining}</span>
        </label>
      )}
      <div className="sheet-actions">
        {question.choices.map((choice) => (
          <button key={choice} className={choice === "keep_both" ? "button primary" : "button"} onClick={() => question.answer(choice, all)}>
            {clashWords[choice]}
          </button>
        ))}
      </div>
    </Sheet>
  );
}
