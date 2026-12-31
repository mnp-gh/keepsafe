// Hands decrypted files to the browser through public/download-sw.js: this
// page reads and opens each range as it is needed, and the worker passes the
// plaintext on as a download or to a media player.
import type { Source } from "./crypto/obsignet";

async function worker(): Promise<ServiceWorker> {
  const registration = await navigator.serviceWorker.register("/download-sw.js", { scope: "/" });
  if (registration.active) return registration.active;
  const installing = (registration.installing ?? registration.waiting)!;
  await new Promise<void>((activated) =>
    installing.addEventListener("statechange", () => installing.state === "activated" && activated()),
  );
  return installing;
}

const randomID = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");

/** Registers a file with the worker; resolves once it is ready for requests. */
async function register(message: object): Promise<MessagePort> {
  const { port1, port2 } = new MessageChannel();
  const ready = new Promise((resolve) => (port1.onmessage = resolve));
  (await worker()).postMessage({ ...message, port: port2 }, [port2]);
  await ready;
  return port1;
}

const PART = 8 << 20; // plaintext bytes read at a time

/** Saves source as name. It resolves when the last byte is handed over. */
export async function download(source: Source, name: string): Promise<void> {
  await save(name, source.size, sourceStream(source).getReader());
}

/** Saves a stream whose length isn't known yet, such as a zip being written; the browser shows no total. */
export async function downloadStream(stream: ReadableStream<Uint8Array>, name: string): Promise<void> {
  await save(name, undefined, stream.getReader());
}

/** source as a stream, read PART bytes at a time as it is pulled, so it is never whole in memory. */
export function sourceStream(source: Source): ReadableStream<Uint8Array> {
  let offset = 0;
  return new ReadableStream(
    {
      async pull(controller) {
        if (offset >= source.size) return controller.close();
        const chunk = await source.slice(offset, Math.min(source.size, offset + PART)).arrayBuffer();
        offset += chunk.byteLength;
        controller.enqueue(new Uint8Array(chunk));
      },
    },
    { highWaterMark: 0 },
  );
}

/** Hands reader's bytes to the worker as the download named name pulls them. */
async function save(name: string, size: number | undefined, reader: ReadableStreamDefaultReader<Uint8Array>): Promise<void> {
  const id = randomID();
  const port = await register({ id, name, size });
  const frame = Object.assign(document.createElement("iframe"), { hidden: true, src: `/download/${id}` });
  document.body.append(frame);
  await new Promise<void>((finished, failed) => {
    port.onmessage = async ({ data }) => {
      if (data.cancel) return reader.cancel().then(finished, finished);
      try {
        const { value, done } = await reader.read();
        if (done) {
          port.postMessage({ done: true });
          return finished();
        }
        const chunk = value.byteOffset === 0 && value.byteLength === value.buffer.byteLength ? value.buffer : value.slice().buffer;
        port.postMessage({ chunk }, [chunk]);
      } catch (err) {
        port.postMessage({ error: String(err) });
        failed(err);
      }
    };
  }).finally(() => setTimeout(() => frame.remove(), 60_000));
}

/** A URL a <video> or <audio> element can play and seek; stop it when done. */
export async function play(source: Source, type: string): Promise<{ url: string; stop: () => void }> {
  const id = randomID();
  const port = await register({ id, kind: "media", size: source.size, type });
  port.onmessage = async ({ data: { start, end, reply } }) => {
    try {
      const chunk = await source.slice(start, end).arrayBuffer();
      reply.postMessage({ chunk }, [chunk]);
    } catch (err) {
      reply.postMessage({ error: String(err) });
    }
  };
  return {
    url: `/media/${id}`,
    stop: () => {
      port.close();
      void worker().then((active) => active.postMessage({ close: id }));
    },
  };
}
