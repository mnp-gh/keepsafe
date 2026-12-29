// Thumbnails, made in the browser for unprotected images and video: a JPEG
// of at most 64 KB that the Gateway keeps with the Version (#67).
import { isHeic, toJPEG } from "./heic";

const MAX_BYTES = 64 << 10;
const EDGE = 240; // longest side in pixels: a 40px row square at up to 6x

/** Whether the browser can show or play a file with this name, and its media type. */
export function mediaType(name: string): string | null {
  const extension = name.toLowerCase().split(".").pop() ?? "";
  const type = mediaTypes[extension];
  if (!type) return null;
  if (type.startsWith("image")) return type;
  const element = document.createElement(type.startsWith("video") ? "video" : "audio");
  if (element.canPlayType(type)) return type;
  // A .mov is the MP4 container: browsers that won't say so for QuickTime (Chrome) play it as MP4.
  return type === "video/quicktime" && element.canPlayType("video/mp4") ? "video/mp4" : null;
}

const mediaTypes: Record<string, string> = {
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  png: "image/png",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  heic: "image/heic",
  heif: "image/heif",
  mp4: "video/mp4",
  m4v: "video/mp4",
  mov: "video/quicktime",
  webm: "video/webm",
  ogv: "video/ogg",
  mp3: "audio/mpeg",
  m4a: "audio/mp4",
  aac: "audio/aac",
  wav: "audio/wav",
  ogg: "audio/ogg",
  oga: "audio/ogg",
  opus: "audio/ogg",
  flac: "audio/flac",
};

/** A thumbnail for file as base64 JPEG, or undefined if it isn't an image or video the browser can draw. */
export async function makeThumbnail(file: Blob): Promise<string | undefined> {
  try {
    const picture = file.type.startsWith("video/")
      ? await videoFile(file)
      : isHeic(file)
        ? await createImageBitmap(file).catch(async () => createImageBitmap(await toJPEG(file)))
        : file.type.startsWith("image/")
          ? await createImageBitmap(file)
          : null;
    return picture ? await drawn(picture) : undefined;
  } catch {
    return undefined; // not something the browser can draw: no thumbnail
  }
}

/** A thumbnail for the video playing at url, as base64 JPEG, or undefined if no frame comes within wait ms. */
export async function videoThumbnail(url: string, wait: number): Promise<string | undefined> {
  try {
    return await drawn(await videoFrame(url, wait));
  } catch {
    return undefined;
  }
}

/** picture drawn at most EDGE pixels a side, as base64 JPEG within MAX_BYTES. */
async function drawn(picture: ImageBitmap | HTMLVideoElement): Promise<string | undefined> {
  // A video element's width is its attribute, 0 here; its picture's size is videoWidth.
  const [width, height] = picture instanceof HTMLVideoElement ? [picture.videoWidth, picture.videoHeight] : [picture.width, picture.height];
  const scale = Math.min(1, EDGE / Math.max(width, height));
  const canvas = Object.assign(document.createElement("canvas"), { width: Math.round(width * scale), height: Math.round(height * scale) });
  canvas.getContext("2d")!.drawImage(picture, 0, 0, canvas.width, canvas.height);
  for (const quality of [0.8, 0.6, 0.4]) {
    const jpeg = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", quality));
    if (jpeg && jpeg.size <= MAX_BYTES) return base64(new Uint8Array(await jpeg.arrayBuffer()));
  }
  return undefined;
}

const FRAME_WAIT_MS = 3000; // iOS Safari may never load a video that isn't on screen (#278)

/** A frame of a video file being uploaded. */
async function videoFile(file: Blob): Promise<HTMLVideoElement> {
  const url = URL.createObjectURL(file);
  try {
    return await videoFrame(url, FRAME_WAIT_MS);
  } finally {
    URL.revokeObjectURL(url);
  }
}

/** A frame about a second in, or the first if the video is shorter; fails if none comes within wait ms. */
async function videoFrame(src: string, wait: number): Promise<HTMLVideoElement> {
  const video = Object.assign(document.createElement("video"), { muted: true, playsInline: true, preload: "auto", src });
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, failed) => (timer = setTimeout(() => failed(new Error("no frame in time")), wait)));
  try {
    await Promise.race([new Promise((loaded, failed) => ((video.onloadeddata = loaded), (video.onerror = failed))), late]);
    video.currentTime = Math.min(1, video.duration / 2 || 0);
    await Promise.race([new Promise((seeked) => (video.onseeked = seeked)), late]);
    return video;
  } finally {
    clearTimeout(timer);
  }
}

function base64(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

/** An object URL showing a thumbnail; revoke it when the row goes. */
export const thumbnailURL = (jpeg: Uint8Array<ArrayBuffer>) => URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
