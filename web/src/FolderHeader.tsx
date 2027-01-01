import type { Entry } from "./gateway";
import { Header } from "./ui";
import type { Crumb } from "./useTrail";

/** The Drive's header: the open folder's trail, or in Select mode how many are selected, with Select All. */
export function FolderHeader(props: {
  entries: Entry[] | undefined;
  partial: boolean | undefined;
  selecting: boolean;
  chosen: number;
  browsingFiles: boolean;
  trail: Crumb[] | null;
  onSelect: (selected: Set<string> | null) => void;
}) {
  const { entries, partial, selecting, chosen, browsingFiles, trail, onSelect } = props;
  const allChosen = !partial && !!entries?.length && chosen === entries.length;
  return (
    <Header
      locked={false}
      lead={
        selecting ? (
          <button className="band-action band-lead" disabled={!entries?.length || partial} onClick={() => onSelect(new Set(allChosen ? [] : (entries ?? []).map((entry) => entry.id)))}>
            {allChosen ? "Deselect All" : "Select All"}
          </button>
        ) : undefined
      }
      actions={
        browsingFiles && (
          <button className="band-action" onClick={() => onSelect(selecting ? null : new Set())}>
            {selecting ? "Done" : "Select"}
          </button>
        )
      }
    >
      {selecting && (
        <p className="crumbs" role="status">
          <span className="number">{chosen}</span>&nbsp;selected
        </p>
      )}
      {!selecting && trail && (
        <nav className="crumbs" aria-label="Folders">
          {trail.map((crumb, i) =>
            i === trail.length - 1 ? (
              <b key={crumb.id} aria-current="page">
                {crumb.name}
              </b>
            ) : (
              <span key={crumb.id}>
                <button className="crumb" onClick={() => history.go(i - trail.length + 1)}>
                  {crumb.name}
                </button>
                <span aria-hidden="true">›</span>
              </span>
            ),
          )}
        </nav>
      )}
    </Header>
  );
}
