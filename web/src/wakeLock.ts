import { useEffect } from "react";

/**
 * Keeps the screen on while awake is true, so the phone doesn't lock while
 * iOS prepares picked files or an upload runs (#276). The browser lets go
 * whenever the page is hidden, so it asks again when the page comes back.
 */
export function useWakeLock(awake: boolean) {
  useEffect(() => {
    if (!awake || !("wakeLock" in navigator)) return;
    let held: WakeLockSentinel | null = null;
    let done = false;
    const hold = () => {
      if (document.visibilityState !== "visible") return;
      navigator.wakeLock.request("screen").then(
        (sentinel) => {
          if (done) sentinel.release();
          else held = sentinel;
        },
        () => {}, // not allowed (low battery, policy): the screen just locks as usual
      );
    };
    hold();
    document.addEventListener("visibilitychange", hold);
    return () => {
      done = true;
      document.removeEventListener("visibilitychange", hold);
      held?.release();
    };
  }, [awake]);
}
