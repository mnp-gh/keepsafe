import { useEffect, useState } from "react";
import { explain, useNotice } from "./ui";

/**
 * A setting's state, flipped at once on a tap and back again if the Gateway
 * refuses (#433). pending is true while the Gateway is saving it; a tap then
 * does nothing, so two saves never race (#577).
 */
export function useFlip(saved: boolean, send: (on: boolean) => Promise<unknown>) {
  const notice = useNotice();
  const [wanted, setWanted] = useState<boolean | null>(null);
  const [pending, setPending] = useState(false);
  useEffect(() => {
    if (wanted === saved && !pending) setWanted(null);
  }, [saved, wanted, pending]);
  const on = wanted ?? saved;
  const flip = () => {
    if (pending) return;
    setWanted(!on);
    setPending(true);
    send(!on).then(
      () => setPending(false),
      (err) => (setPending(false), setWanted(null), notice({ text: explain(err) })),
    );
  };
  return { on, pending, flip };
}
