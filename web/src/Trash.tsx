import { useQueries, type UseQueryResult } from "@tanstack/react-query";
import { useState } from "react";
import { trash } from "./api";
import type { Entry, Session } from "./gateway";
import { Listing } from "./Listing";
import { Row } from "./Row";
import { keys, useCompartments, useEmptyTrash, usePurgeEntry, useRestoreEntry } from "./queries";
import { Confirm, Icon, explain, useNotice } from "./ui";

/** Every space's Trash on one page: the drive's first (the Owner's only), then each Compartment's that holds anything. */
export function Trash({ session }: { session: Session }) {
  const compartments = useCompartments(session);
  const spaces = [
    ...(session.role === "owner" ? [{ key: "drive", name: "Drive", session: session.in() }] : []),
    ...(compartments.data ?? []).map((compartment) => ({ key: compartment.id, name: compartment.name, session: session.in(compartment.id) })),
  ];
  const trashes = useQueries({ queries: spaces.map((space) => ({ queryKey: keys.trash(space.key), queryFn: () => trash(space.session) })) });
  const loading = compartments.isPending || trashes.some((trash) => trash.isPending);
  const shown = spaces.map((space, i) => ({ space, trash: trashes[i] })).filter(({ trash }) => trash.isError || !!trash.data?.length);

  if (!shown.length)
    return (
      <>
        <h1 className="section">Trash</h1>
        {loading ? (
          <ul className="rows" aria-busy="true" aria-label="Loading">
            {[0, 1].map((i) => (
              <li key={i} className="row skeleton" />
            ))}
          </ul>
        ) : (
          <p className="quiet empty">Trash is empty. Deleted files wait here for 30 days before they are gone for good.</p>
        )}
      </>
    );
  return (
    <>
      {shown.map(({ space, trash }) => (
        <TrashSection key={space.key} session={space.session} name={space.name} trash={trash} />
      ))}
      <p className="quiet">
        {session.role === "owner" ? "Tap an item to restore it." : "Tap something you added to restore it. Only the Owner can delete permanently."} Items are kept for 30 days.
      </p>
    </>
  );
}

function TrashSection({ session, name, trash }: { session: Session; name: string; trash: UseQueryResult<Entry[]> }) {
  const notice = useNotice();
  const [confirm, setConfirm] = useState<{ title: string; body: string; action: string; working: string; run: () => Promise<unknown> } | null>(null);
  const owner = session.role === "owner";
  const restore = useRestoreEntry(session);
  const purge = usePurgeEntry(session);
  const empty = useEmptyTrash(session);
  const count = trash.data?.length ?? 0;
  const act = (run: () => Promise<unknown>) => run().catch((err) => notice({ text: explain(err) }));

  return (
    <>
      <Listing
        title={name}
        query={trash}
        empty=""
        row={(entry) => (
          <Row
            session={session}
            key={entry.id}
            entry={entry}
            onOpen={() => (notice({ text: `Restoring ${entry.name}…` }), act(() => restore.mutateAsync(entry.id).then(() => notice({ text: `${entry.name} restored` }))))}
            actions={
              owner && (
                <button
                  className="row-more"
                  aria-label={`Delete ${entry.name} permanently`}
                  onClick={() =>
                    setConfirm({
                      title: `Delete ${entry.name} permanently?`,
                      body: "It can't be restored afterwards, not even with the Recovery Phrase.",
                      action: "Delete permanently",
                      working: "Deleting…",
                      run: () => purge.mutateAsync(entry.id).then(() => notice({ text: `${entry.name} deleted permanently` })),
                    })
                  }
                >
                  <Icon name="trash" />
                </button>
              )
            }
          />
        )}
      />
      {owner && !!trash.data?.length && (
        <button
          className="button danger wide trash-empty"
          onClick={() =>
            setConfirm({
              title: `Empty ${name}'s Trash?`,
              body: `${count === 1 ? "1 item" : `${count} items`} will be deleted permanently. They can't be restored afterwards.`,
              action: "Empty Trash",
              working: "Emptying…",
              run: () => {
                return empty.mutateAsync().then(() => notice({ text: `${name}'s Trash emptied: ${count === 1 ? "1 item" : `${count} items`} deleted` }));
              },
            })
          }
        >
          Empty {name}'s Trash
        </button>
      )}
      {confirm && <Confirm {...confirm} danger onConfirm={() => act(confirm.run)} onClose={() => setConfirm(null)} />}
    </>
  );
}
