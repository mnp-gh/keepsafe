// Runs the real WebAssembly in Node and checks it against the Gateway's own
// Go code, played by internal/transport/testdata/peer.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { KeepsafeCrypto, PROTECT_HEADER_SIZE, generateFilePassword, UPLOAD_PART_SIZE, overheadOf, plaintextSize, protectedRange, protectedSize, type UploadPart } from "./keepsafe";
import { serve } from "./serve";

const repo = join(import.meta.dirname, "../../..");
let keepsafe: KeepsafeCrypto;
let peerBinary: string;

beforeAll(async () => {
  keepsafe = await KeepsafeCrypto.load(readFileSync(join(repo, "web/public/keepsafe.wasm")), channel());
  peerBinary = join(mkdtempSync(join(tmpdir(), "keepsafe-peer-")), "peer");
  execFileSync("go", ["build", "-o", peerBinary, "./internal/transport/testdata/peer"], { cwd: repo });
}, 120_000);

function peer(args: (string | number)[], input: Uint8Array = new Uint8Array()): Uint8Array {
  return execFileSync(peerBinary, args.map(String), { input, stdio: ["pipe", "pipe", "pipe"], maxBuffer: 64 << 20 });
}

const hex = (bytes: Uint8Array) => Buffer.from(bytes).toString("hex");

/** A two-key Session Secret, as a handoff to a two-root drive gives. */
const newSecret = () => crypto.getRandomValues(new Uint8Array(64));

/** Node has no Web Worker, so the wasm is served in-process over a MessageChannel. */
function channel() {
  const { port1, port2 } = new MessageChannel();
  serve(port2);
  return port1;
}

describe("Session handoff", () => {
  for (const [keys, size] of [["", 32], ["2", 64]] as const) {
    it(`to ${keys ? "two transport keys" : "one transport key"} opens on the Gateway only for its identity, with a ${size}-byte secret`, async () => {
      const [privateKeys, publicKeys] = new TextDecoder().decode(peer(["keypair", ...(keys ? [keys] : [])])).trim().split("\n");
      const { wrapped, secret } = await keepsafe.newHandoff(Buffer.from(publicKeys, "hex"), "owner@example.com");
      const again = await keepsafe.newHandoff(Buffer.from(publicKeys, "hex"), "owner@example.com");

      expect(secret).toHaveLength(size);
      expect(hex(again.secret)).not.toBe(hex(secret));
      expect(hex(peer(["unwrap-session-secret", privateKeys, "owner@example.com"], wrapped))).toBe(hex(secret));
      expect(() => peer(["unwrap-session-secret", privateKeys, "someone@example.com"], wrapped)).toThrow();
    });
  }

  it("refuses public keys that aren't one or two", async () => {
    await expect(keepsafe.newHandoff(new Uint8Array(10), "owner@example.com")).rejects.toThrow();
  });
});

describe("secure transport secret", () => {
  it("is handed off for its identity only, and seals requests in suite 2 that the Gateway opens", async () => {
    const [privateKeys, publicKeys] = new TextDecoder().decode(peer(["keypair", "2"])).trim().split("\n");
    const { sent, secret } = await keepsafe.newSecureHandoff(Buffer.from(publicKeys, "hex"), "owner@example.com");
    expect(secret).toHaveLength(128);
    expect(hex(peer(["open-secure-handoff", privateKeys, "owner@example.com"], sent))).toBe(hex(secret));
    expect(() => peer(["open-secure-handoff", privateKeys, "someone@example.com"], sent)).toThrow();

    const sealed = await keepsafe.sealRequest(secret, "r1", "POST", "/compartments/c1/entries/root/children", new TextEncoder().encode("{}"));
    expect(sealed[1]).toBe(2); // the seal header's suite
    expect(new TextDecoder().decode(peer(["open-request", hex(secret), "r1", "POST", "/compartments/c1/entries/root/children"], sealed))).toBe("{}");
  });
});

describe("phrase C", () => {
  it("comes from the Gateway only for the handoff's identity, and goes back to it wrapped", async () => {
    const [privateKeys, publicKeys] = new TextDecoder().decode(peer(["keypair", "2"])).trim().split("\n");
    const { handoff, keys } = await keepsafe.newPhraseCHandoff(Buffer.from(publicKeys, "hex"), "owner@example.com");
    const sealed = peer(["send-phrase-c", privateKeys, "owner@example.com", "c1 words\nc2 words"], handoff);

    expect(keys).toHaveLength(128);
    expect(await keepsafe.openPhraseC(keys, "owner@example.com", sealed)).toBe("c1 words\nc2 words");
    await expect(keepsafe.openPhraseC(keys, "someone@example.com", sealed)).rejects.toThrow();

    const wrapped = await keepsafe.wrapPhraseC(Buffer.from(publicKeys, "hex"), "typed words", "owner@example.com");
    expect(new TextDecoder().decode(peer(["unwrap-phrase-c", privateKeys, "owner@example.com"], wrapped))).toBe("typed words");
    expect(() => peer(["unwrap-phrase-c", privateKeys, "someone@example.com"], wrapped)).toThrow();
  });

  it("needs both transport keys", async () => {
    const [, publicKeys] = new TextDecoder().decode(peer(["keypair"])).trim().split("\n");
    await expect(keepsafe.newPhraseCHandoff(Buffer.from(publicKeys, "hex"), "owner@example.com")).rejects.toThrow();
  });
});

describe("Recovery Phrase", () => {
  for (const keys of ["", "2"]) {
    it(`unwraps with ${keys ? "both Unlock Keys" : "the Unlock Key"} only for the identity it was wrapped for, and never as a Session Secret`, async () => {
      const [privateKeys, publicKeys] = new TextDecoder().decode(peer(["keypair", ...(keys ? [keys] : [])])).trim().split("\n");
      const phrase = "abandon ability able about above absent";
      const wrapped = await keepsafe.wrapRecoveryPhrase(Buffer.from(publicKeys, "hex"), phrase, "owner@example.com");

      expect(new TextDecoder().decode(peer(["unwrap-recovery-phrase", privateKeys, "owner@example.com"], wrapped))).toBe(phrase);
      expect(() => peer(["unwrap-recovery-phrase", privateKeys, "someone@example.com"], wrapped)).toThrow();
      expect(() => peer(["unwrap-session-secret", privateKeys, "owner@example.com"], wrapped)).toThrow();
    });
  }
});

describe("fingerprint", () => {
  it("is the first 128 bits of SHA-256, in groups of four", async () => {
    const key = new Uint8Array([1, 2, 3]);
    const digits = createHash("sha256").update(key).digest("hex").slice(0, 32);
    expect(await keepsafe.fingerprint(key)).toBe(digits.match(/.{4}/g)!.join("-"));
  });
});

describe("Upload Parts", () => {
  const file = new Blob([new Uint8Array(2 * UPLOAD_PART_SIZE + 1000).map((_, i) => i % 251)]);

  async function partsOf(secret: Uint8Array, fromOffset?: number): Promise<UploadPart[]> {
    const parts: UploadPart[] = [];
    for await (const part of keepsafe.sealUploadParts(secret, "upload-1", file, fromOffset)) parts.push(part);
    return parts;
  }

  it("cover the file and open on the Gateway at their own offset only", async () => {
    const secret = newSecret();
    const parts = await partsOf(secret);
    expect(parts.map((part) => part.offset)).toEqual([0, UPLOAD_PART_SIZE, 2 * UPLOAD_PART_SIZE]);

    const opened = parts.map((part) => peer(["open-upload-part", hex(secret), "upload-1", part.offset], part.sealed));
    expect(Buffer.concat(opened).equals(Buffer.from(await file.arrayBuffer()))).toBe(true);
    expect(() => peer(["open-upload-part", hex(secret), "upload-1", 0], parts[1].sealed)).toThrow();
  });

  it("resume from an offset, in a new session", async () => {
    const parts = await partsOf(newSecret(), UPLOAD_PART_SIZE);
    expect(parts.map((part) => part.offset)).toEqual([UPLOAD_PART_SIZE, 2 * UPLOAD_PART_SIZE]);
  });
});

describe("File Password", () => {
  const password = "correct horse battery";
  const file = new Uint8Array(UPLOAD_PART_SIZE + 70_000).map((_, i) => (i * 7) % 253);

  for (const secure of [false, true])
  it(`protects a file in Upload Parts that the Gateway's Go code opens, and resumes between Parts${secure ? ", in suite 2" : ""}`, async () => {
    const secret = newSecret();
    const header = await keepsafe.newProtectedHeader(secure);
    expect(overheadOf(header)).toBe(secure ? 96 : 32);
    const key = await keepsafe.protectedKey(password, header);
    const parts: UploadPart[] = [];
    for await (const part of keepsafe.sealProtectedParts(secret, "u1", new Blob([file]), key, header)) parts.push(part);
    const protectedFile = Buffer.concat(parts.map((part) => peer(["open-upload-part", hex(secret), "u1", part.offset], part.sealed)));

    expect(protectedFile.length).toBe(protectedSize(file.length, overheadOf(header)));
    expect(plaintextSize(protectedFile.length, overheadOf(header))).toBe(file.length);
    expect(Buffer.from(peer(["open-protected", password], protectedFile)).equals(Buffer.from(file))).toBe(true);
    expect(() => peer(["open-protected", "a wrong password"], protectedFile)).toThrow();

    const resumed: UploadPart[] = [];
    for await (const part of keepsafe.sealProtectedParts(secret, "u1", new Blob([file]), key, header, parts[1].offset)) resumed.push(part);
    expect(resumed.map((part) => part.offset)).toEqual([parts[1].offset]);
  });

  for (const suite of ["1", "2"])
  it(`opens any range of a file the Go code protected in suite ${suite}`, async () => {
    const protectedFile = peer(["seal-protected", password, suite], file);
    const header = protectedFile.subarray(0, PROTECT_HEADER_SIZE);
    const key = await keepsafe.protectedKey(password, header);
    for (const [start, end] of [[0, 10], [65_530, 65_540], [UPLOAD_PART_SIZE, file.length]]) {
      const range = protectedRange(start, end, file.length, overheadOf(header));
      const opened = await keepsafe.openProtected(key, header, range.firstSegment, protectedFile.subarray(range.from, range.to), range.final);
      expect(hex(opened.subarray(range.skip, range.skip + end - start))).toBe(hex(file.subarray(start, end)));
    }
  });

  it("refuses a File Password under 8 characters", async () => {
    await expect(keepsafe.protectedKey("7 chars", await keepsafe.newProtectedHeader())).rejects.toThrow();
  });
});

describe("downloads", () => {
  const secret = new Uint8Array(32).fill(9);
  const content = new TextEncoder().encode("a range of a Version ".repeat(10_000));
  const sealed = () => peer(["seal-download", hex(secret), "/versions/v1", "v1", 4096], content);

  it("open what the Gateway sealed", async () => {
    expect(hex(await keepsafe.openDownload(secret, "/versions/v1", "v1", 4096, sealed()))).toBe(hex(content));
  });

  it("refuse another request's response, or one altered in transit", async () => {
    const response = sealed();
    await expect(keepsafe.openDownload(secret, "/versions/v2", "v1", 4096, response)).rejects.toThrow();
    await expect(keepsafe.openDownload(secret, "/versions/v1", "v1", 0, response)).rejects.toThrow();
    response[response.length - 1] ^= 1;
    await expect(keepsafe.openDownload(secret, "/versions/v1", "v1", 4096, response)).rejects.toThrow();
  });
});

describe("request and response bodies", () => {
  it("open on the other side only for their request", async () => {
    const secret = newSecret();
    const requestID = keepsafe.newRequestID();
    const body = new TextEncoder().encode('{"name":"report.pdf"}');

    const sealed = await keepsafe.sealRequest(secret, requestID, "POST", "/uploads", body);
    expect(hex(peer(["open-request", hex(secret), requestID, "POST", "/uploads"], sealed))).toBe(hex(body));
    expect(() => peer(["open-request", hex(secret), requestID, "POST", "/trash"], sealed)).toThrow();

    const response = peer(["seal-response", hex(secret), requestID, "POST", "/uploads"], body);
    expect(hex(await keepsafe.openResponse(secret, requestID, "POST", "/uploads", response))).toBe(hex(body));
    await expect(keepsafe.openResponse(secret, keepsafe.newRequestID(), "POST", "/uploads", response)).rejects.toThrow();
  });
});

describe("generateFilePassword", () => {
  it("makes 12 unambiguous characters in groups of four, different each time", () => {
    const made = new Set(Array.from({ length: 200 }, generateFilePassword));
    expect(made.size).toBe(200);
    for (const password of made) expect(password).toMatch(/^[a-km-zA-HJ-NP-Z2-9]{4}(-[a-km-zA-HJ-NP-Z2-9]{4}){2}$/);
  });
});
