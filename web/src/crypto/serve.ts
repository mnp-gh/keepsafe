// The worker's side of KeepsafeCrypto: it runs cmd/keepsafe-wasm and answers
// the page's calls (#175).
import "./wasm_exec.js";

// Defined by wasm_exec.js, which ships with the Go toolchain.
declare class Go {
  importObject: WebAssembly.Imports;
  run(instance: WebAssembly.Instance): Promise<void>;
}

// What cmd/keepsafe-wasm sets on globalThis. Failures come back as Errors.
export interface Wasm {
  fingerprint(publicKey: Uint8Array): string | Error;
  newHandoff(transportKeys: Uint8Array, identity: string): { wrapped: Uint8Array<ArrayBuffer>; secret: Uint8Array<ArrayBuffer> } | Error;
  wrapRecoveryPhrase(unlockKeys: Uint8Array, phrase: string, identity: string): Uint8Array<ArrayBuffer> | Error;
  newSecureHandoff(transportKeys: Uint8Array, identity: string): { sent: Uint8Array<ArrayBuffer>; secret: Uint8Array<ArrayBuffer> } | Error;
  newPhraseCHandoff(transportKeys: Uint8Array, identity: string): { handoff: Uint8Array<ArrayBuffer>; keys: Uint8Array<ArrayBuffer> } | Error;
  openPhraseC(keys: Uint8Array, identity: string, sealed: Uint8Array): string | Error;
  wrapPhraseC(transportKeys: Uint8Array, phrase: string, identity: string): Uint8Array<ArrayBuffer> | Error;
  protectHeader(secure: boolean): Uint8Array<ArrayBuffer> | Error;
  protectKey(password: string, header: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  protectSeal(key: Uint8Array, header: Uint8Array, firstSegment: number, plaintext: Uint8Array, final: boolean): Uint8Array<ArrayBuffer> | Error;
  protectOpen(key: Uint8Array, header: Uint8Array, firstSegment: number, sealed: Uint8Array, final: boolean): Uint8Array<ArrayBuffer> | Error;
  passkeySeal(userID: Uint8Array, prf: Uint8Array, bound: Uint8Array, phrases: string): Uint8Array<ArrayBuffer> | Error;
  passkeyOpen(userID: Uint8Array, prf: Uint8Array, bound: Uint8Array, sealed: Uint8Array): string | Error;
  sealUploadPart(sessionSecret: Uint8Array, uploadID: string, offset: number, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openDownload(sessionSecret: Uint8Array, path: string, versionID: string, rangeStart: number, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  sealRequest(sessionSecret: Uint8Array, requestID: string, method: string, path: string, plaintext: Uint8Array): Uint8Array<ArrayBuffer> | Error;
  openResponse(sessionSecret: Uint8Array, requestID: string, method: string, path: string, sealed: Uint8Array): Uint8Array<ArrayBuffer> | Error;
}

/** One end of a channel to serve: a Worker, the worker's own scope, or a MessagePort. */
export interface Port {
  postMessage(message: unknown, transfer: Transferable[]): void;
  onmessage: ((event: MessageEvent) => void) | null;
}

/** Runs the WebAssembly for the KeepsafeCrypto at the other end of port. Its first message is the module. */
export function serve(port: Port) {
  let wasm: Promise<Wasm>;
  port.onmessage = async ({ data: { id, name, args } }) => {
    let result: unknown;
    try {
      if (name === "load") {
        wasm = start(args[0]);
        result = await wasm.then(() => true);
      } else result = ((await wasm)[name as keyof Wasm] as (...args: unknown[]) => unknown)(...args);
    } catch (err) {
      result = err;
    }
    port.postMessage({ id, result }, result instanceof Uint8Array ? [result.buffer] : []);
  };
}

async function start(module: BufferSource): Promise<Wasm> {
  const go = new Go();
  const { instance } = await WebAssembly.instantiate(module, go.importObject);
  void go.run(instance); // settles only if the Go program exits; it sets keepsafeWasm before it waits
  return (globalThis as unknown as { keepsafeWasm: Wasm }).keepsafeWasm;
}
