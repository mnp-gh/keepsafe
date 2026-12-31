// The browser's encryption: the Gateway's own Go code (cmd/obsignet-wasm),
// compiled to WebAssembly, so Cloudflare only ever sees ciphertext
// (ADR-0006). This module only gives it types and reads files in Parts.
// The module runs in a Web Worker (worker.ts), so deriving a File Password
// key never blocks the page (#175).
import type { Port, Wasm } from "./serve";

/** Plaintext bytes per Upload Part; the same as transport.UploadPartSize. */
export const UPLOAD_PART_SIZE = 16 << 20;

// The File Password layer's layout (internal/protect, internal/seal).
/** The File Password header and the seal header after it. */
export const PROTECT_HEADER_SIZE = 30 + 22;
const SEGMENT_SIZE = 64 << 10;
/** Where the seal header's suite byte is: after the 30-byte File Password prefix and the seal format. */
const SUITE_AT = 31;
/**
 * The bytes each 64 KiB segment of a protected file gains, from its header:
 * 32, or 96 for one made in a secure Compartment (seal suite 2, #250).
 */
export const overheadOf = (header: Uint8Array) => (header[SUITE_AT] === 2 ? 96 : 32);
/** The overhead to assume with no header to hand, for a size shown rounded: within 0.1%. */
const SHOWN_OVERHEAD = 32;
/** Protected bytes per Upload Part's worth of plaintext. */
const protectedBlockSize = (overhead: number) => (UPLOAD_PART_SIZE / SEGMENT_SIZE) * (SEGMENT_SIZE + overhead);
/** The shortest File Password, in characters. */
export const MIN_FILE_PASSWORD = 8;

// No 0/O, 1/l/I: a generated File Password is often read off a screen and typed.
const PASSWORD_ALPHABET = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";

/** A random File Password: 12 characters in groups of four, about 70 bits. */
export function generateFilePassword(): string {
  const chars: string[] = [];
  while (chars.length < 12) {
    for (const byte of crypto.getRandomValues(new Uint8Array(32))) {
      // Bytes past the last whole multiple of the alphabet would favour its first letters.
      if (byte < 256 - (256 % PASSWORD_ALPHABET.length) && chars.length < 12) chars.push(PASSWORD_ALPHABET[byte % PASSWORD_ALPHABET.length]);
    }
  }
  return chars.join("").match(/.{4}/g)!.join("-");
}

/** How long a protected file of plaintext bytes is, with overheadOf its header. */
export function protectedSize(plaintext: number, overhead: number): number {
  return PROTECT_HEADER_SIZE + plaintext + Math.max(1, Math.ceil(plaintext / SEGMENT_SIZE)) * overhead;
}

/**
 * The protected bytes to fetch for plaintext [start, end) of a file of
 * size plaintext bytes, and where the plaintext starts in what they open to.
 */
export function protectedRange(start: number, end: number, size: number, overhead: number) {
  const sealedSegment = SEGMENT_SIZE + overhead;
  const first = Math.floor(start / SEGMENT_SIZE);
  const last = Math.max(first, Math.ceil(Math.min(end, size) / SEGMENT_SIZE) - 1);
  const segments = Math.max(1, Math.ceil(size / SEGMENT_SIZE));
  return {
    from: PROTECT_HEADER_SIZE + first * sealedSegment,
    to: Math.min(protectedSize(size, overhead), PROTECT_HEADER_SIZE + (last + 1) * sealedSegment), // exclusive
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

/**
 * How much plaintext a protected file of protectedBytes holds, with
 * overheadOf its header; without one, near enough to show rounded.
 */
export function plaintextSize(protectedBytes: number, overhead = SHOWN_OVERHEAD): number {
  const body = protectedBytes - PROTECT_HEADER_SIZE;
  return body - Math.max(1, Math.ceil(body / (SEGMENT_SIZE + overhead))) * overhead;
}

export interface UploadPart {
  offset: number; // where the Part's plaintext starts in the file
  sealed: Uint8Array<ArrayBuffer>;
}

export class ObsignetCrypto {
  private readonly pending = new Map<number, (result: unknown) => void>();
  private nextID = 0;

  private constructor(private readonly port: Port) {
    port.onmessage = ({ data: { id, result } }) => {
      this.pending.get(id)!(result);
      this.pending.delete(id);
    };
  }

  /**
   * Starts the WebAssembly module (public/obsignet.wasm) in a Web Worker, or
   * behind port, a channel whose other end is served (tests: Node has no Worker).
   */
  static async load(module: BufferSource, port: Port = new Worker(new URL("./worker.ts", import.meta.url), { type: "module" })): Promise<ObsignetCrypto> {
    const obsignet = new ObsignetCrypto(port);
    check(await obsignet.send("load", [module]));
    return obsignet;
  }

  private send(name: string, args: unknown[]): Promise<unknown> {
    const id = this.nextID++;
    this.port.postMessage({ id, name, args }, []);
    return new Promise((resolve) => this.pending.set(id, resolve));
  }

  /** Calls the WebAssembly function name in the worker; it throws what the function failed with. */
  private async call<K extends keyof Wasm>(name: K, ...args: Parameters<Wasm[K]>): Promise<Exclude<ReturnType<Wasm[K]>, Error>> {
    return check((await this.send(name, args)) as ReturnType<Wasm[K]>) as Exclude<ReturnType<Wasm[K]>, Error>;
  }


  /** The short form of a public key that the Owner compares by eye and the browser pins. */
  fingerprint(publicKey: Uint8Array): Promise<string> {
    return this.call("fingerprint", publicKey);
  }

  /**
   * Starts a session with the Gateway's transport keys, as GET
   * /transport-key serves them, for the caller's Access identity: what to
   * send, and the Session Secret. Keep the secret in memory only, never in
   * browser storage, so a reload starts a new session (ADR-0006). With two
   * keys it is the exports of two exchanges, 64 bytes (#247).
   */
  newHandoff(transportKeys: Uint8Array, identity: string): Promise<{ wrapped: Uint8Array<ArrayBuffer>; secret: Uint8Array<ArrayBuffer> }> {
    return this.call("newHandoff", transportKeys, identity);
  }

  /** Wraps the Recovery Phrases to the Gateway's Unlock Keys, one or A then B, for the Owner's Access identity (ADR-0008, #247). */
  wrapRecoveryPhrase(unlockKeys: Uint8Array, phrase: string, identity: string): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("wrapRecoveryPhrase", unlockKeys, phrase, identity);
  }

  /**
   * Starts a secure transport secret (#310) with both transport keys, while
   * the secure Compartments are open: what to send as POST /secure/keys's
   * handoff, and the secret that seals requests about a secure Compartment
   * in seal suite 2, used where the Session Secret would be. Memory only.
   */
  newSecureHandoff(transportKeys: Uint8Array, identity: string): Promise<{ sent: Uint8Array<ArrayBuffer>; secret: Uint8Array<ArrayBuffer> }> {
    return this.call("newSecureHandoff", transportKeys, identity);
  }

  /**
   * Starts a phrase C handoff (#250) with both transport keys: what to send
   * as POST /key-c's handoff, and the keys to open the new phrase C with.
   */
  newPhraseCHandoff(transportKeys: Uint8Array, identity: string): Promise<{ handoff: Uint8Array<ArrayBuffer>; keys: Uint8Array<ArrayBuffer> }> {
    return this.call("newPhraseCHandoff", transportKeys, identity);
  }

  /** Opens the new phrase C that POST /key-c sent, under newPhraseCHandoff's keys. */
  openPhraseC(keys: Uint8Array, identity: string, sealed: Uint8Array): Promise<string> {
    return this.call("openPhraseC", keys, identity, sealed);
  }

  /** Seals phrase C, as the Owner typed it, for POST /secure/open. */
  wrapPhraseC(transportKeys: Uint8Array, phrase: string, identity: string): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("wrapPhraseC", transportKeys, phrase, identity);
  }

  /**
   * Reads file in Upload Parts from fromOffset, sealing each for its upload
   * and offset. One Part is in memory at a time. Pass the offset the Gateway
   * last accepted to resume, even in a new session.
   */
  async *sealUploadParts(sessionSecret: Uint8Array, uploadID: string, file: Source, fromOffset = 0): AsyncGenerator<UploadPart> {
    for (let offset = fromOffset; offset < file.size; offset += UPLOAD_PART_SIZE) {
      const plaintext = new Uint8Array(await file.slice(offset, offset + UPLOAD_PART_SIZE).arrayBuffer());
      yield { offset, sealed: await this.call("sealUploadPart", sessionSecret, uploadID, offset, plaintext) };
    }
  }

  /** A fresh File Password header for a file about to be protected; secure for one in a secure Compartment. */
  newProtectedHeader(secure = false): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("protectHeader", secure);
  }

  /** Derives a protected file's key from its File Password (Argon2id, then scrypt for format 2; slow on purpose). */
  protectedKey(password: string, header: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("protectKey", password, header);
  }

  /**
   * Like sealUploadParts, but each Part carries the file protected by its
   * File Password: the header, then the next Upload Part's worth of
   * plaintext sealed under key. fromOffset is in protected bytes, as the
   * Gateway reports it.
   */
  async *sealProtectedParts(sessionSecret: Uint8Array, uploadID: string, file: Source, key: Uint8Array, header: Uint8Array, fromOffset = 0): AsyncGenerator<UploadPart> {
    const blocks = Math.max(1, Math.ceil(file.size / UPLOAD_PART_SIZE));
    const blockSize = protectedBlockSize(overheadOf(header));
    const firstBlock = fromOffset === 0 ? 0 : (fromOffset - PROTECT_HEADER_SIZE) / blockSize;
    if (!Number.isInteger(firstBlock)) throw new Error("obsignet: an offset between protected Parts");
    for (let block = firstBlock; block < blocks; block++) {
      const plaintext = new Uint8Array(await file.slice(block * UPLOAD_PART_SIZE, (block + 1) * UPLOAD_PART_SIZE).arrayBuffer());
      const sealed = await this.call("protectSeal", key, header, (block * UPLOAD_PART_SIZE) / SEGMENT_SIZE, plaintext, block === blocks - 1);
      const part = block === 0 ? concat(header, sealed) : sealed;
      const offset = block === 0 ? 0 : PROTECT_HEADER_SIZE + block * blockSize;
      yield { offset, sealed: await this.call("sealUploadPart", sessionSecret, uploadID, offset, part) };
    }
  }

  /** Opens protected segments fetched for protectedRange. */
  openProtected(key: Uint8Array, header: Uint8Array, firstSegment: number, sealed: Uint8Array, final: boolean): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("protectOpen", key, header, firstSegment, sealed, final);
  }

  /**
   * Opens one download response: the range of a Version starting at
   * rangeStart, requested at path. It throws if a byte was altered or the
   * response belongs to another request.
   */
  openDownload(sessionSecret: Uint8Array, path: string, versionID: string, rangeStart: number, sealed: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("openDownload", sessionSecret, path, versionID, rangeStart, sealed);
  }

  /**
   * Seals the Recovery Phrases for Passkey Unlock under the passkey's user ID
   * and, if its manager gave one, PRF secret (empty if not), bound to bound (#248).
   */
  passkeySeal(userID: Uint8Array, prf: Uint8Array, bound: Uint8Array, phrases: string): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("passkeySeal", userID, prf, bound, phrases);
  }

  /** Opens what passkeySeal made; the wrong passkey or binding throws. */
  passkeyOpen(userID: Uint8Array, prf: Uint8Array, bound: Uint8Array, sealed: Uint8Array): Promise<string> {
    return this.call("passkeyOpen", userID, prf, bound, sealed);
  }

  /**
   * A new request ID, sent in the X-Obsignet-Request header. Every request
   * gets its own, and its body and response are bound to it.
   */
  newRequestID(): string {
    return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");
  }

  /** Seals a request body for the Gateway, bound to its request ID, method and path. */
  sealRequest(sessionSecret: Uint8Array, requestID: string, method: string, path: string, plaintext: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("sealRequest", sessionSecret, requestID, method, path, plaintext);
  }

  /** Opens the Gateway's response body to the request with this ID, method and path. */
  openResponse(sessionSecret: Uint8Array, requestID: string, method: string, path: string, sealed: Uint8Array): Promise<Uint8Array<ArrayBuffer>> {
    return this.call("openResponse", sessionSecret, requestID, method, path, sealed);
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
