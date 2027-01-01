import { useState } from "react";
import type { Entry } from "./gateway";

/** Which of the Drive's sheets are open: Add, the Camera, a new Compartment, and Move or Copy with the entries they take. */
export function useSheets() {
  const [adding, setAdding] = useState(false);
  const [camera, setCamera] = useState(false);
  const [making, setMaking] = useState(false);
  const [moving, setMoving] = useState<Entry[] | null>(null);
  const [copying, setCopying] = useState<Entry[] | null>(null);
  return { adding, setAdding, camera, setCamera, making, setMaking, moving, setMoving, copying, setCopying };
}

/** The Drive's open sheets, as useSheets gives them. */
export type Sheets = ReturnType<typeof useSheets>;
