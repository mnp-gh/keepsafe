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
  protectHeader(): Uint8Array<ArrayBuffer> | Error;
  protectKey(password: string, header: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  protectSeal(key: Uint8Array, header: Uint8Array, firstSegment: number, plaintext: Uint8Array, final: boolean): Uint8Array<ArrayBuffer> | Error;
  protectOpen(key: Uint8Array, header: Uint8Array, firstSegment: number, sealed: Uint8Array, final: boolean): Uint8Array<ArrayBuffer> | Error;
  sealUploadPart(sessionSecret: Uint8Array, uploadID: string, offset: number, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openDownload(sessionSecret: Uint8Array, path: string, versionID: string, rangeStart: number, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  sealRequest(sessionSecret: Uint8Array, requestID: string, method: string, path: string, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openResponse(sessionSecret: Uint8Array, requestID: string, method: string, path: string, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
}

/** Plaintext bytes per Upload Part; the same as transport.UploadPartSize. */
export const UPLOAD_PART_SIZE = 8 << 20;

// The File Password layer's layout (internal/protect, internal/seal).
/** The File Password header and the seal header after it. */
export const PROTECT_HEADER_SIZE = 30 + 22;
const SEGMENT_SIZE = 64 << 10;
const SEALED_SEGMENT_SIZE = SEGMENT_SIZE + 32;
/** Protected bytes per Upload Part's worth of plaintext. */
const PROTECTED_BLOCK_SIZE = (UPLOAD_PART_SIZE / SEGMENT_SIZE) * SEALED_SEGMENT_SIZE;
/** The shortest File Password, in characters. */
export const MIN_FILE_PASSWORD = 10;

// No 0/O, 1/l/I: a generated File Password is often read off a screen and typed.
const PASSWORD_ALPHABET = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";

/** A random File Password: 20 characters in groups of four, about 116 bits. */
export function generateFilePassword(): string {
  const chars: string[] = [];
  while (chars.length < 20) {
    for (const byte of crypto.getRandomValues(new Uint8Array(32))) {
      // Bytes past the last whole multiple of the alphabet would favour its first letters.
      if (byte < 256 - (256 % PASSWORD_ALPHABET.length) && chars.length < 20) chars.push(PASSWORD_ALPHABET[byte % PASSWORD_ALPHABET.length]);
    }
  }
  return chars.join("").match(/.{4}/g)!.join("-");
}

/** How long a protected file of plaintext bytes is. */
export function protectedSize(plaintext: number): number {
  return PROTECT_HEADER_SIZE + plaintext + Math.max(1, Math.ceil(plaintext / SEGMENT_SIZE)) * 32;
}

/**
 * The protected bytes to fetch for plaintext [start, end) of a file of
 * size plaintext bytes, and where the plaintext starts in what they open to.
 */
export function protectedRange(start: number, end: number, size: number) {
  const first = Math.floor(start / SEGMENT_SIZE);
  const last = Math.max(first, Math.ceil(Math.min(end, size) / SEGMENT_SIZE) - 1);
  const segments = Math.max(1, Math.ceil(size / SEGMENT_SIZE));
  return {
    from: PROTECT_HEADER_SIZE + first * SEALED_SEGMENT_SIZE,
    to: Math.min(protectedSize(size), PROTECT_HEADER_SIZE + (last + 1) * SEALED_SEGMENT_SIZE), // exclusive
    firstSegment: first,
    final: last === segments - 1,
    skip: start - first * SEGMENT_SIZE,
  };
}

/**
 * Bytes to upload or read by range: a Blob, or anything else that reads a
 * range of itself, such as a Version being re-encrypted.
 */
export interface Source {
  size: number;
  slice(start: number, end: number): { arrayBuffer(): Promise<ArrayBuffer> };
}

/** How much plaintext a protected file of protectedBytes holds. */
export function plaintextSize(protectedBytes: number): number {
  const body = protectedBytes - PROTECT_HEADER_SIZE;
  return body - Math.max(1, Math.ceil(body / SEALED_SEGMENT_SIZE)) * 32;
}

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
  async *sealUploadParts(sessionSecret: Uint8Array, uploadID: string, file: Source, fromOffset = 0): AsyncGenerator<UploadPart> {
    for (let offset = fromOffset; offset < file.size; offset += UPLOAD_PART_SIZE) {
      const plaintext = new Uint8Array(await file.slice(offset, offset + UPLOAD_PART_SIZE).arrayBuffer());
      yield { offset, sealed: check(this.wasm.sealUploadPart(sessionSecret, uploadID, offset, plaintext)) };
    }
  }

  /** A fresh File Password header for a file about to be protected. */
  newProtectedHeader(): Uint8Array<ArrayBuffer> {
    return check(this.wasm.protectHeader());
  }

  /** Derives a protected file's key from its File Password (Argon2id; slow on purpose). */
  protectedKey(password: string, header: Uint8Array): Uint8Array<ArrayBuffer> {
    return check(this.wasm.protectKey(password, header));
  }

  /**
   * Like sealUploadParts, but each Part carries the file protected by its
   * File Password: the header, then the next Upload Part's worth of
   * plaintext sealed under key. fromOffset is in protected bytes, as the
   * Gateway reports it.
   */
  async *sealProtectedParts(sessionSecret: Uint8Array, uploadID: string, file: Source, key: Uint8Array, header: Uint8Array, fromOffset = 0): AsyncGenerator<UploadPart> {
    const blocks = Math.max(1, Math.ceil(file.size / UPLOAD_PART_SIZE));
    const firstBlock = fromOffset === 0 ? 0 : (fromOffset - PROTECT_HEADER_SIZE) / PROTECTED_BLOCK_SIZE;
    if (!Number.isInteger(firstBlock)) throw new Error("keepsafe: an offset between protected Parts");
    for (let block = firstBlock; block < blocks; block++) {
      const plaintext = new Uint8Array(await file.slice(block * UPLOAD_PART_SIZE, (block + 1) * UPLOAD_PART_SIZE).arrayBuffer());
      const sealed = check(this.wasm.protectSeal(key, header, (block * UPLOAD_PART_SIZE) / SEGMENT_SIZE, plaintext, block === blocks - 1));
      const part = block === 0 ? concat(header, sealed) : sealed;
      const offset = block === 0 ? 0 : PROTECT_HEADER_SIZE + block * PROTECTED_BLOCK_SIZE;
      yield { offset, sealed: check(this.wasm.sealUploadPart(sessionSecret, uploadID, offset, part)) };
    }
  }

  /** Opens protected segments fetched for protectedRange. */
  openProtected(key: Uint8Array, header: Uint8Array, firstSegment: number, sealed: Uint8Array, final: boolean): Uint8Array<ArrayBuffer> {
    return check(this.wasm.protectOpen(key, header, firstSegment, sealed, final));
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

function concat(a: Uint8Array, b: Uint8Array): Uint8Array<ArrayBuffer> {
  const joined = new Uint8Array(a.length + b.length);
  joined.set(a);
  joined.set(b, a.length);
  return joined;
}

function check<T>(result: T | Error): T {
  if (result instanceof Error) throw result;
  return result;
}
