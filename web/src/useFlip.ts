import { useEffect, useState } from "react";
import { explain, useNotice } from "./ui";

/** A setting's state, flipped at once on a tap and back again if the Gateway refuses (#433). */
export function useFlip(saved: boolean, send: (on: boolean) => Promise<unknown>) {
  const notice = useNotice();
  const [wanted, setWanted] = useState<boolean | null>(null);
  useEffect(() => {
    if (wanted === saved) setWanted(null);
  }, [saved, wanted]);
  const on = wanted ?? saved;
  const flip = () => {
    setWanted(!on);
    send(!on).catch((err) => (setWanted(null), notice({ text: explain(err) })));
  };
  return { on, flip };
}
