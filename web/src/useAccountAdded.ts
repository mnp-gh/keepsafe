import { useEffect } from "react";
import { useNotice } from "./ui";

/** Back from Google after adding a Google Drive account (#431): says how it went, and clears the answer from the address. */
export function useAccountAdded() {
  const notice = useNotice();
  useEffect(() => {
    const back = new URLSearchParams(location.hash.slice(1));
    const added = back.get("account-added"),
      failed = back.get("account-error");
    if (added === null && failed === null) return;
    history.replaceState(null, "", location.pathname + location.search);
    notice({ text: added !== null ? `${added} added` : `Google Drive wasn't added: ${failed}. Try again from Add Google Drive.` });
  }, [notice]);
}
