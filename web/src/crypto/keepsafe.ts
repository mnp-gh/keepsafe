// The browser's encryption: the Gateway's own Go code (cmd/keepsafe-wasm),
// compiled to WebAssembly, so Cloudflare only ever sees ciphertext
// (ADR-0006). This module only gives it types and reads files in Parts.
import "./wasm_exec.js";

// Defined by wasm_exec.js, which ships with the Go toolchain.
declare class Go {
  importObject: WebAssembly.Imports;
  run(instance: WebAssembly.Instance): Promise<void>;
}

// What cmd/keepsafe-wasm sets on globalThis. Failures come back as Errors.
interface Wasm {
  fingerprint(publicKey: Uint8Array): string | Error;
  wrapSessionSecret(transportKey: Uint8Array, sessionSecret: Uint8Array, identity: string): Uint8Array<ArrayBuffer> | Error;
  wrapRecoveryPhrase(unlockKey: Uint8Array, phrase: string, identity: string): Uint8Array<ArrayBuffer> | Error;
  sealUploadPart(sessionSecret: Uint8Array, uploadID: string, offset: number, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openDownload(sessionSecret: Uint8Array, path: string, versionID: string, rangeStart: number, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  sealRequest(sessionSecret: Uint8Array, requestID: string, method: string, path: string, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openResponse(sessionSecret: Uint8Array, requestID: string, method: string, path: string, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
}

/** Plaintext bytes per Upload Part; the same as transport.UploadPartSize. */
export const UPLOAD_PART_SIZE = 8 << 20;

export interface UploadPart {
  offset: number; // where the Part's plaintext starts in the file
  sealed: Uint8Array<ArrayBuffer>;
}

export class KeepsafeCrypto {
  private constructor(private readonly wasm: Wasm) {}

  /** Starts the WebAssembly module (public/keepsafe.wasm). */
  static async load(module: BufferSource): Promise<KeepsafeCrypto> {
    const go = new Go();
    const { instance } = await WebAssembly.instantiate(module, go.importObject);
    void go.run(instance); // settles only if the Go program exits; it sets keepsafeWasm before it waits
    return new KeepsafeCrypto((globalThis as unknown as { keepsafeWasm: Wasm }).keepsafeWasm);
  }

  /**
   * Makes a new Session Secret. Keep it in memory only, never in browser
   * storage, so a reload starts a new session (ADR-0006).
   */
  newSessionSecret(): Uint8Array<ArrayBuffer> {
    return crypto.getRandomValues(new Uint8Array(32));
  }

  /** The short form of a public key that the Owner compares by eye and the browser pins. */
  fingerprint(publicKey: Uint8Array): string {
    return check(this.wasm.fingerprint(publicKey));
  }

  /** Wraps the Session Secret to the Gateway's transport key, for the Owner's Access identity. */
  wrapSessionSecret(transportKey: Uint8Array, sessionSecret: Uint8Array, identity: string): Uint8Array<ArrayBuffer> {
    return check(this.wasm.wrapSessionSecret(transportKey, sessionSecret, identity));
  }

  /** Wraps the Recovery Phrase to the Gateway's Unlock Key, for the Owner's Access identity (ADR-0008). */
  wrapRecoveryPhrase(unlockKey: Uint8Array, phrase: string, identity: string): Uint8Array<ArrayBuffer> {
    return check(this.wasm.wrapRecoveryPhrase(unlockKey, phrase, identity));
  }

  /**
   * Reads file in Upload Parts from fromOffset, sealing each for its upload
   * and offset. One Part is in memory at a time. Pass the offset the Gateway
   * last accepted to resume, even in a new session.
   */
  async *sealUploadParts(sessionSecret: Uint8Array, uploadID: string, file: Blob, fromOffset = 0): AsyncGenerator<UploadPart> {
    for (let offset = fromOffset; offset < file.size; offset += UPLOAD_PART_SIZE) {
      const plaintext = new Uint8Array(await file.slice(offset, offset + UPLOAD_PART_SIZE).arrayBuffer());
      yield { offset, sealed: check(this.wasm.sealUploadPart(sessionSecret, uploadID, offset, plaintext)) };
    }
  }

  /**
   * Opens one download response: the range of a Version starting at
   * rangeStart, requested at path. It throws if a byte was altered or the
   * response belongs to another request.
   */
  openDownload(sessionSecret: Uint8Array, path: string, versionID: string, rangeStart: number, sealed: Uint8Array): Uint8Array<ArrayBuffer> {
    return check(this.wasm.openDownload(sessionSecret, path, versionID, rangeStart, sealed));
  }

  /**
   * A new request ID, sent in the X-Keepsafe-Request header. Every request
   * gets its own, and its body and response are bound to it.
   */
  newRequestID(): string {
    return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
  }

  /** Seals a request body for the Gateway, bound to its request ID, method and path. */
  sealRequest(sessionSecret: Uint8Array, requestID: string, method: string, path: string, plaintext: Uint8Array): Uint8Array<ArrayBuffer> {
    return check(this.wasm.sealRequest(sessionSecret, requestID, method, path, plaintext));
  }

  /** Opens the Gateway's response body to the request with this ID, method and path. */
  openResponse(sessionSecret: Uint8Array, requestID: string, method: string, path: string, sealed: Uint8Array): Uint8Array<ArrayBuffer> {
    return check(this.wasm.openResponse(sessionSecret, requestID, method, path, sealed));
  }
}

function check<T>(result: T | Error): T {
  if (result instanceof Error) throw result;
  return result;
}
