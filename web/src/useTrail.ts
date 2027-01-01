import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { Compartment, Entry } from "./gateway";

/** The Drive's tabs. */
export type Tab = "drive" | "shared" | "trash" | "more";

/** One folder in a trail: id is "root" for a space's root, and space is a Compartment's ID on its root. */
export interface Crumb {
  id: string;
  name: string;
  space?: string;
}

const sharedCrumb: Crumb = { id: "shared", name: "Shared" };

/**
 * The open tab, and the folders open in the Drive and Shared tabs. Folders
 * are history entries carrying only their ID; names stay in memory, so a
 * reload starts at the root. A Guest with one Compartment goes straight into
 * it. onMoved runs whenever Back or a tab change leaves the folder.
 */
export function useTrail(owner: boolean, compartments: Compartment[] | undefined, onMoved: () => void) {
  const [tab, setTab] = useState<Tab>(owner && location.hash.startsWith("#account-") ? "more" : owner ? "drive" : "shared");
  const [driveTrail, setDriveTrail] = useState<Crumb[]>([{ id: "root", name: "Drive" }]);
  const [sharedTrail, setSharedTrail] = useState<Crumb[]>([sharedCrumb]);
  const tabRef = useRef(tab);
  tabRef.current = tab;
  const browsing = tab === "shared" ? "shared" : "drive";
  const trail = browsing === "shared" ? sharedTrail : driveTrail;
  const setTrail = browsing === "shared" ? setSharedTrail : setDriveTrail;

  function openCompartment(compartment: Compartment) {
    history.pushState(null, "", `#/c/${compartment.id}`);
    setSharedTrail([sharedCrumb, { id: "root", name: compartment.name, space: compartment.id }]);
  }

  const enteredOnly = useRef(false);
  useEffect(() => {
    if (owner || enteredOnly.current || compartments?.length !== 1) return;
    enteredOnly.current = true;
    openCompartment(compartments[0]);
  }, [owner, compartments]);

  const moved = useEffectEvent(onMoved);
  useEffect(() => {
    if (location.hash) history.replaceState(null, "", location.pathname);
    const back = () => {
      const folderID = location.hash.match(/^#\/f\/(.+)$/)?.[1];
      const compartmentID = location.hash.match(/^#\/c\/(.+)$/)?.[1];
      const cut = (trail: Crumb[]) => {
        const at = trail.findIndex((crumb) => (folderID ? crumb.id === folderID : crumb.space === compartmentID));
        return at >= 0 ? trail.slice(0, at + 1) : trail.slice(0, 1);
      };
      (tabRef.current === "shared" ? setSharedTrail : setDriveTrail)(cut);
      moved();
    };
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);

  return {
    tab,
    trail,
    folder: trail[trail.length - 1],
    space: trail.find((crumb) => crumb.space),
    browsing,
    openCompartment,
    open(entry: Entry) {
      history.pushState(null, "", `#/f/${entry.id}`);
      setTrail((trail) => [...trail, { id: entry.id, name: entry.name }]);
    },
    switchTab(next: Tab) {
      onMoved();
      setTab(next);
    },
  };
}
