// HEIC/HEIF for browsers that can't draw it (#280): Safari does natively;
// elsewhere libheif turns it into a JPEG in heic.worker.ts, started on first use.

let worker: Worker | undefined;
let queue: Promise<unknown> = Promise.resolve(); // the worker decodes one image at a time

/** Whether blob, named name, is HEIC or HEIF. */
export const isHeic = (blob: Blob, name = blob instanceof File ? blob.name : "") => /^image\/hei[cf]/.test(blob.type) || /\.hei[cf]$/i.test(name);

/** blob itself if this browser can draw it, else a JPEG of it. */
export async function drawable(blob: Blob): Promise<Blob> {
  try {
    (await createImageBitmap(blob)).close();
    return blob;
  } catch {
    return toJPEG(blob);
  }
}

/** A JPEG of the HEIC or HEIF in blob, made in the worker. */
export function toJPEG(blob: Blob): Promise<Blob> {
  const decoded = queue.then(
    () =>
      new Promise<Blob>((resolve, reject) => {
        worker ??= new Worker(new URL("./heic.worker.ts", import.meta.url), { type: "module" });
        worker.onmessage = ({ data }) => (data instanceof Blob ? resolve(data) : reject(new Error(data)));
        worker.onerror = (event) => (worker!.terminate(), (worker = undefined), reject(new Error(event.message))); // a fresh one next time
        worker.postMessage(blob);
      }),
  );
  queue = decoded.catch(() => {});
  return decoded;
}
