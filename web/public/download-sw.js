// Streams files the page decrypts, so the Session Secret and File Passwords
// never leave the page and a file is never whole in memory (ADR-0006).
// /download/<id> is a download the browser pulls from start to end;
// /media/<id> answers a player's Range requests, one range at a time.
const pending = new Map();
const media = new Map();
const MEDIA_RANGE = 2 << 20; // bytes per answer to an open-ended Range

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

self.addEventListener("message", (event) => {
  const { id, name, size, type, port, kind, close } = event.data;
  if (close) return media.delete(close);
  (kind === "media" ? media : pending).set(id, { name, size, type, port });
  port.postMessage({ ready: true });
});

self.addEventListener("fetch", (event) => {
  const [, kind, id] = new URL(event.request.url).pathname.match(/^\/(download|media)\/([0-9a-f]+)$/) ?? [];
  if (kind === "download" && pending.has(id)) {
    const download = pending.get(id);
    pending.delete(id);
    event.respondWith(streamed(download));
  }
  if (kind === "media" && media.has(id)) event.respondWith(ranged(media.get(id), event.request.headers.get("Range")));
});

function streamed({ name, size, port }) {
  const stream = new ReadableStream({
    // One request at a time: pull settles only once the page answers, so the
    // stream never asks again while the page is still reading the last range.
    pull: (controller) =>
      new Promise((answered) => {
        port.onmessage = ({ data }) => {
          if (data.chunk) controller.enqueue(new Uint8Array(data.chunk)); // a body stream takes only Uint8Array
          if (data.done) controller.close();
          if (data.error) controller.error(new Error(data.error));
          answered();
        };
        port.postMessage({ pull: true });
      }),
    cancel: () => port.postMessage({ cancel: true }),
  }, { highWaterMark: 1 });
  return new Response(stream, {
    headers: {
      "Content-Type": "application/octet-stream",
      ...(size !== undefined && { "Content-Length": String(size) }), // a zip being written has no length yet
      "Content-Disposition": `attachment; filename*=UTF-8''${encodeURIComponent(name)}`,
      ...guarded,
    },
  });
}

// guarded keeps a decrypted file from being sniffed as another type, or from
// running script on the app's origin if it is HTML or SVG opened in a tab (#205).
const guarded = { "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "sandbox; default-src 'none'" };

// ranged asks the page for one range of the file and answers it as 206.
async function ranged({ size, type, port }, header) {
  const [, from, to] = header?.match(/^bytes=(\d+)-(\d*)$/) ?? [, "0", ""];
  const start = Number(from);
  const end = Math.min(size, to ? Number(to) + 1 : start + MEDIA_RANGE, start + MEDIA_RANGE);
  if (start >= size) return new Response(null, { status: 416, headers: { "Content-Range": `bytes */${size}` } });
  const { port1, port2 } = new MessageChannel();
  const answer = new Promise((resolve) => (port1.onmessage = ({ data }) => resolve(data)));
  port.postMessage({ start, end, reply: port2 }, [port2]);
  const { chunk, error } = await answer;
  if (error) return new Response(error, { status: 502 });
  return new Response(chunk, {
    status: 206,
    headers: { "Content-Type": type, "Content-Range": `bytes ${start}-${end - 1}/${size}`, "Content-Length": String(chunk.byteLength), "Accept-Ranges": "bytes", ...guarded },
  });
}
