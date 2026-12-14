// Downloads a Version through public/download-sw.js: this page reads and
// opens each range as the browser pulls it, and the worker hands the
// plaintext to the browser's own download as one stream.
import type { Session } from "./gateway";

async function worker(): Promise<ServiceWorker> {
  const registration = await navigator.serviceWorker.register("/download-sw.js", { scope: "/download/" });
  if (registration.active) return registration.active;
  const installing = (registration.installing ?? registration.waiting)!;
  await new Promise<void>((activated) =>
    installing.addEventListener("statechange", () => installing.state === "activated" && activated()),
  );
  return installing;
}

/** Saves a Version as name. It resolves when the last byte is handed over. */
export async function download(session: Session, entry: string, version: string, name: string, size: number): Promise<void> {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
  const { port1, port2 } = new MessageChannel();
  const ready = new Promise((resolve) => (port1.onmessage = resolve));
  (await worker()).postMessage({ id, name, size, port: port2 }, [port2]);
  await ready;

  const frame = Object.assign(document.createElement("iframe"), { hidden: true, src: `/download/${id}` });
  document.body.append(frame);
  let offset = 0;
  await new Promise<void>((finished, failed) => {
    port1.onmessage = async ({ data }) => {
      if (data.cancel) return finished();
      try {
        if (offset >= size) {
          port1.postMessage({ done: true });
          return finished();
        }
        const { data: chunk } = await session.read(entry, version, offset);
        offset += chunk.length;
        port1.postMessage({ chunk }, [chunk.buffer]);
      } catch (err) {
        port1.postMessage({ error: String(err) });
        failed(err);
      }
    };
  }).finally(() => setTimeout(() => frame.remove(), 60_000));
}
