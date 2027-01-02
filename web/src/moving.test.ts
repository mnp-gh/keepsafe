import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { Movement } from "./gateway";
import { MovingSection } from "./Moving";

const shown = (space: string, more: Partial<Movement>) =>
  renderToStaticMarkup(createElement(MovingSection, { moving: [{ kind: "journal", space, from: ["a"], to: ["b"], files: 0, bytes: 0, working: true, ...more }], names: (id) => id, places: (id) => id }));

it("says how much of a Journal is copied, then that it is being checked (#657)", () => {
  expect(shown("", {})).toContain(">copying<");
  expect(shown("", { done: 1240, total: 3800 })).toContain(`>copying · ${(1240).toLocaleString()} of ${(3800).toLocaleString()}<`);
  expect(shown("album", { done: 0, total: 12 })).toContain(">moving · 0 of 12<");
  expect(shown("album", { done: 12, total: 12 })).toContain(">checking<");
  expect(shown("", { done: 3, total: 12, stuck: "no room" })).toContain(">stuck: no room<");
});
