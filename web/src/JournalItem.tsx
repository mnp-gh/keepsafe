import { useState } from "react";
import type { Account, Movement, Session } from "./gateway";
import { useSetJournal, useStatus } from "./queries";
import { Barred } from "./Shared";
import { Confirm, explain, Icon, useNotice } from "./ui";

/** Whether an account's sheet offers to keep the drive's Journal there, to stop, or says why it can't stop (#554). */
export function journalChoice(accounts: Account[], moving: Movement[], account: Account): "keep" | "stop" | "last" | "none" {
  if (moving.some((each) => each.kind === "journal" && !each.space && !each.to?.length)) return "none";
  if (account.journal_wanted) return "stop";
  if (account.journal) return accounts.filter((each) => each.journal).length > 2 ? "stop" : "last";
  return account.draining || account.archive || account.state !== "ok" ? "none" : "keep";
}

/** Keeps the drive's Journal on an account, or stops, from its sheet (#554). */
export function JournalItem({ session, account, name, onStop, onClose }: { session: Session; account: Account; name: string; onStop: () => void; onClose: () => void }) {
  const gateway = useStatus();
  const keeping = useSetJournal(session, account.id);
  const notice = useNotice();
  const choice = journalChoice(gateway.data?.accounts ?? [], gateway.data?.moving ?? [], account);
  if (choice === "none") return null;
  if (choice === "last") return <Barred icon="file" label="Stop keeping the drive's Journal here" reason="The drive's Journal needs two accounts. Keep it on another one first." />;
  const keep = () =>
    keeping.mutateAsync(true).then(
      () => {
        notice({ text: `Copying the drive's Journal to ${name}` });
        onClose();
      },
      (err) => notice({ text: explain(err) }),
    );
  return (
    <button className="sheet-item" aria-busy={keeping.isPending} onClick={() => (choice === "stop" ? onStop() : keeping.isPending || void keep())}>
      <Icon name="file" />
      {choice === "stop" ? "Stop keeping the drive's Journal here" : "Keep the drive's Journal here"}
    </button>
  );
}

/** Asks before an account's copy of the drive's Journal goes (#554). */
export function StopJournal({ session, account, name, onClose, onDone }: { session: Session; account: Account; name: string; onClose: () => void; onDone: () => void }) {
  const stopping = useSetJournal(session, account.id);
  const notice = useNotice();
  return (
    <Confirm
      title={`Stop keeping the drive's Journal on ${name}?`}
      body={`Its copy is deleted from ${name}. The other accounts that keep the drive's Journal go on as they are.`}
      action="Stop keeping it"
      working="Stopping…"
      onConfirm={() =>
        stopping.mutateAsync(false).then(
          () => {
            notice({ text: `${name} no longer keeps the drive's Journal` });
            onDone();
          },
          (err) => notice({ text: explain(err) }),
        )
      }
      onClose={onClose}
    />
  );
}
