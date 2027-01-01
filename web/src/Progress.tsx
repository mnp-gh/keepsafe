import { Confirm, formatSize } from "./ui";
import type { Downloading } from "./useDownloads";
import type { Upload, Uploads } from "./useUploads";

function Working({ text }: { text: string }) {
  return (
    <section className="upload" role="status">
      <span>{text}</span>
      <span className="sweep" />
    </section>
  );
}

function DownloadProgress({ downloading }: { downloading: Downloading }) {
  return (
    <section className="upload" aria-label="Download progress">
      <span>
        Downloading <b>{downloading.name}</b>
        {downloading.total - downloading.done > 1 && <span className="quiet"> and {downloading.total - downloading.done - 1} more</span>}
      </span>
      <span className="number">
        {downloading.done + 1} of {downloading.total}
        {downloading.part && ` · ${downloading.part}`}
      </span>
      <progress max={downloading.total} value={downloading.done} aria-label="Files downloaded" />
    </section>
  );
}

function UploadProgress({ upload, full, uploads }: { upload: Upload; full: boolean; uploads: Uploads }) {
  const { stopper, setStopping } = uploads;
  return (
    <section className="upload" aria-label="Upload progress">
      {upload.files ? (
        <>
          <span>
            Uploading{" "}
            <b>
              {(upload.done ?? 0).toLocaleString()} of {upload.files.toLocaleString()} files
            </b>
          </span>
          <span className="number">{full ? "Waiting for room" : `${formatSize(upload.sent)} of ${formatSize(upload.size)}`}</span>
          <progress max={upload.size || 1} value={upload.sent} aria-label="Batch uploaded" />
        </>
      ) : (
        <>
          <span>
            Uploading <b>{upload.name}</b>
          </span>
          <span className="number">{full ? "Waiting for room" : `${upload.size ? Math.floor((upload.sent / upload.size) * 100) : 100}%`}</span>
          <progress max={upload.size || 1} value={upload.sent} aria-label={`${upload.name} uploaded`} />
        </>
      )}
      {stopper.current && (
        <button className="link stop" onClick={() => (upload.files ? setStopping(true) : stopper.current?.abort())}>
          Cancel
        </button>
      )}
    </section>
  );
}

/** What the Drive is busy with, above the tab bar: waiting for room, uploads, downloads, moves to the Trash and other batches under way. */
export function Progress(props: { uploads: Uploads; full: boolean; working: string | null; trashing: number; gathering: boolean; downloading: Downloading | null }) {
  const { uploads, full, working, trashing, gathering, downloading } = props;
  const { upload, preparing, stopping, stopper, setStopping } = uploads;
  return (
    <>
      {full && !upload && (
        <section className="upload full" role="status">
          Waiting for room: the Gateway is Storing what it has. This carries on by itself.
        </section>
      )}
      {preparing && !upload && <Working text="Preparing your files…" />}
      {trashing > 0 && !upload && !downloading && <Working text={`Moving ${trashing === 1 ? "1 item" : `${trashing} items`} to Trash…`} />}
      {working && !upload && !downloading && !trashing && <Working text={working} />}
      {gathering && !upload && <Working text="Finding everything in the folders…" />}
      {downloading && !upload && <DownloadProgress downloading={downloading} />}
      {stopping && upload?.files && (
        <Confirm
          title="Stop uploading?"
          body={`${(upload.done ?? 0).toLocaleString()} of ${upload.files.toLocaleString()} files are done and stay. The rest aren't uploaded; pick the same files again to carry on.`}
          action="Stop uploading"
          dismiss="Keep uploading"
          danger
          onConfirm={() => stopper.current?.abort()}
          onClose={() => setStopping(false)}
        />
      )}
      {upload && <UploadProgress upload={upload} full={full} uploads={uploads} />}
    </>
  );
}
