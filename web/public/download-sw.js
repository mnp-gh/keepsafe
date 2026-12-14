// Streams a download that the page decrypts. The page sends plaintext
// through a MessagePort as the browser pulls it, so the Session Secret
// never leaves the page and a file is never whole in memory (ADR-0006).
const pending = new Map();

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

self.addEventListener("message", (event) => {
  const { id, name, size, port } = event.data;
  pending.set(id, { name, size, port });
  port.postMessage({ ready: true });
});

self.addEventListener("fetch", (event) => {
  const id = new URL(event.request.url).pathname.match(/^\/download\/([0-9a-f]+)$/)?.[1];
  const download = id && pending.get(id);
  if (!download) return;
  pending.delete(id);
  const { name, size, port } = download;
  const stream = new ReadableStream({
    start(controller) {
      port.onmessage = ({ data }) => {
        if (data.chunk) controller.enqueue(data.chunk);
        if (data.done) controller.close();
        if (data.error) controller.error(new Error(data.error));
      };
    },
    pull: () => port.postMessage({ pull: true }),
    cancel: () => port.postMessage({ cancel: true }),
  }, { highWaterMark: 1 });
  event.respondWith(new Response(stream, {
    headers: {
      "Content-Type": "application/octet-stream",
      "Content-Length": String(size),
      "Content-Disposition": `attachment; filename*=UTF-8''${encodeURIComponent(name)}`,
    },
  }));
});
