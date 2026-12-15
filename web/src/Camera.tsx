// The camera, inside the page: what it captures goes straight into memory
// and is uploaded from there, so no copy lands in the phone's gallery.
import { useEffect, useRef, useState } from "react";
import { Confirm, Icon } from "./ui";

type Mode = "photo" | "video";

/** A date-time name for a capture: "Photo 2026-12-15 11.42.03.jpg". */
function captureName(mode: Mode, extension: string, chosen: string): string {
  const at = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  const stamp = `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())} ${pad(at.getHours())}.${pad(at.getMinutes())}.${pad(at.getSeconds())}`;
  return `${chosen.trim() || `${mode === "photo" ? "Photo" : "Video"} ${stamp}`}.${extension}`;
}

// MP4 where the browser records it (Safari), else WebM.
const videoType = ["video/mp4", "video/webm;codecs=vp9,opus", "video/webm"].find((type) => typeof MediaRecorder !== "undefined" && MediaRecorder.isTypeSupported(type)) ?? "";

/** Captures queue in memory until Done; the File Password is chosen afterwards, for all of them. */
export function Camera({ onDone, onClose }: { onDone: (files: File[]) => void; onClose: () => void }) {
  const [mode, setMode] = useState<Mode>("photo");
  const [facing, setFacing] = useState<"environment" | "user">("environment");
  const [stream, setStream] = useState<MediaStream>();
  const [error, setError] = useState("");
  const [recording, setRecording] = useState<{ recorder: MediaRecorder; started: number }>();
  const [elapsed, setElapsed] = useState(0);
  const [taken, setTaken] = useState<{ blob: Blob; url: string; mode: Mode }>();
  const [name, setName] = useState("");
  const [queued, setQueued] = useState<File[]>([]);
  const [discarding, setDiscarding] = useState(false);
  const viewfinder = useRef<HTMLVideoElement>(null);

  // A new stream whenever the camera or the need for sound changes.
  useEffect(() => {
    if (taken) return;
    let opened: MediaStream | undefined;
    navigator.mediaDevices
      ?.getUserMedia({ video: { facingMode: facing }, audio: mode === "video" })
      .then((media) => ((opened = media), setStream(media), setError("")))
      .catch((err: Error) => setError(err.name === "NotAllowedError" ? "Keepsafe isn't allowed to use the camera. Allow it in the browser's site settings." : "No camera is available."));
    if (!navigator.mediaDevices) setError("This browser can't use the camera here.");
    return () => opened?.getTracks().forEach((track) => track.stop());
  }, [facing, mode, taken]);

  useEffect(() => {
    if (viewfinder.current && stream) viewfinder.current.srcObject = stream;
  }, [stream]);

  useEffect(() => {
    if (!recording) return;
    const timer = setInterval(() => setElapsed(Math.floor((Date.now() - recording.started) / 1000)), 500);
    return () => clearInterval(timer);
  }, [recording]);

  useEffect(() => () => taken && URL.revokeObjectURL(taken.url), [taken]);

  function shutter() {
    if (!stream || !viewfinder.current) return;
    if (mode === "photo") {
      const video = viewfinder.current;
      const canvas = Object.assign(document.createElement("canvas"), { width: video.videoWidth, height: video.videoHeight });
      canvas.getContext("2d")!.drawImage(video, 0, 0);
      canvas.toBlob((blob) => blob && setTaken({ blob, url: URL.createObjectURL(blob), mode }), "image/jpeg", 0.92);
      return;
    }
    if (recording) return recording.recorder.stop();
    const parts: Blob[] = [];
    const recorder = new MediaRecorder(stream, videoType ? { mimeType: videoType } : undefined);
    recorder.ondataavailable = (event) => parts.push(event.data);
    recorder.onstop = () => {
      const blob = new Blob(parts, { type: recorder.mimeType.split(";")[0] });
      setRecording(undefined);
      setTaken({ blob, url: URL.createObjectURL(blob), mode: "video" });
    };
    recorder.start(1000);
    setElapsed(0);
    setRecording({ recorder, started: Date.now() });
  }

  /** The capture under review, as a file. */
  function kept(): File {
    const extension = taken!.mode === "photo" ? "jpg" : taken!.blob.type.includes("mp4") ? "mp4" : "webm";
    return new File([taken!.blob], captureName(taken!.mode, extension, name), { type: taken!.blob.type });
  }

  function another() {
    setQueued((queued) => [...queued, kept()]);
    setTaken(undefined);
    setName("");
  }

  const close = () => (queued.length ? setDiscarding(true) : onClose());

  return (
    <div className="camera" role="dialog" aria-modal="true" aria-label="Camera">
      <div className="player-bar">
        <span className="player-name">{taken ? "Keep this?" : "Camera"}</span>
        {queued.length > 0 && (
          <span className="lock-state">
            <span className="number">{queued.length}</span> taken
          </span>
        )}
        <button className="band-action" onClick={close} disabled={!!recording}>
          Close
        </button>
      </div>

      <div className="player-stage">
        {error && (
          <p className="error" role="alert">
            {error}
          </p>
        )}
        {!taken && !error && !stream && <p className="quiet">Waiting for the camera…</p>}
        {!taken && !error && <video ref={viewfinder} className="player-media" autoPlay playsInline muted aria-label="Viewfinder" />}
        {taken?.mode === "photo" && <img className="player-media" src={taken.url} alt="The photo you took" />}
        {taken?.mode === "video" && <video className="player-media" src={taken.url} controls playsInline />}
      </div>

      {taken ? (
        <div className="camera-review">
          <label htmlFor="capture-name">Name (optional)</label>
          <input id="capture-name" value={name} onChange={(event) => setName(event.target.value)} placeholder={captureName(taken.mode, "", "").slice(0, -1)} autoComplete="off" />
          <div className="sheet-actions">
            <button className="button" onClick={() => (setTaken(undefined), setName(""))}>
              Retake
            </button>
            <button className="button" onClick={another}>
              Take another
            </button>
            <button className="button primary" onClick={() => onDone([...queued, kept()])}>
              Done{queued.length ? ` (${queued.length + 1})` : ""}
            </button>
          </div>
        </div>
      ) : (
        <div className="camera-controls">
          <div className="camera-modes" role="radiogroup" aria-label="Mode">
            {(["photo", "video"] as const).map((each) => (
              <button key={each} role="radio" aria-checked={mode === each} className="camera-mode" disabled={!!recording} onClick={() => setMode(each)}>
                {each === "photo" ? "Photo" : "Video"}
              </button>
            ))}
          </div>
          <div className="camera-row">
            <span className="camera-time" aria-live="polite">
              {recording && `Recording ${Math.floor(elapsed / 60)}:${String(elapsed % 60).padStart(2, "0")}`}
            </span>
            <button
              className={recording ? "shutter recording" : `shutter ${mode}`}
              aria-label={mode === "photo" ? "Take photo" : recording ? "Stop recording" : "Start recording"}
              disabled={!stream}
              onClick={shutter}
            />
            <button className="icon-button flip" aria-label="Switch camera" disabled={!!recording} onClick={() => setFacing(facing === "user" ? "environment" : "user")}>
              <Icon name="flip" />
            </button>
          </div>
          {queued.length > 0 && !recording && (
            <button className="button primary camera-done" onClick={() => onDone(queued)}>
              Done ({queued.length})
            </button>
          )}
        </div>
      )}
      {discarding && (
        <Confirm
          title={`Discard ${queued.length === 1 ? "1 capture" : `${queued.length} captures`}?`}
          body="They haven't been uploaded, and they exist only in this page."
          action="Discard"
          danger
          onConfirm={onClose}
          onClose={() => setDiscarding(false)}
        />
      )}
    </div>
  );
}
