import { useEffect, type RefObject } from "react";

/** Selects a name in input up to its extension, so typing replaces the name and keeps the type. */
export function useNameSelection(input: RefObject<HTMLInputElement | null>, initial: string) {
  useEffect(() => {
    const dot = initial.lastIndexOf(".");
    input.current?.setSelectionRange(0, dot > 0 ? dot : initial.length);
  }, [input, initial]);
}
