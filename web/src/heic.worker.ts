// The Web Worker that turns HEIC/HEIF into JPEG for browsers that can't draw
// it (#280). A same-origin worker, so the app's CSP needs no blob: workers;
// libheif's wasm is bundled in and compiled here, off the main thread.
import libheif from "libheif-js/libheif-wasm/libheif-bundle.mjs";

const heif = libheif();

self.onmessage = async ({ data }: MessageEvent<Blob>) => {
  try {
    const images = new heif.HeifDecoder().decode(new Uint8Array(await data.arrayBuffer()));
    const image = images.find((image) => image.is_primary()) ?? images[0];
    if (!image) throw new Error("not a HEIC image");
    const width = image.get_width();
    const height = image.get_height();
    const pixels = new ImageData(width, height);
    await new Promise((shown, failed) => image.display(pixels, (done) => (done ? shown(done) : failed(new Error("couldn't decode this HEIC image")))));
    for (const each of images) each.free();
    const canvas = new OffscreenCanvas(width, height);
    canvas.getContext("2d")!.putImageData(pixels, 0, 0);
    postMessage(await canvas.convertToBlob({ type: "image/jpeg" }));
  } catch (err) {
    postMessage(err instanceof Error ? err.message : String(err));
  }
};
