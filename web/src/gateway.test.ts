// Runs Session against a fake Gateway whose crypto is the Gateway's own Go
// code (internal/transport/testdata/peer), to check sealed calls, a lost
// session and an Upload Part that fails.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { KeepsafeCrypto, UPLOAD_PART_SIZE } from "./crypto/keepsafe";
import { Session } from "./gateway";

const repo = join(import.meta.dirname, "../..");
let crypto: KeepsafeCrypto;
let peerBinary: string;
let privateKey: string;
let publicKey: Uint8Array<ArrayBuffer>;

beforeAll(async () => {
  crypto = await KeepsafeCrypto.load(readFileSync(join(repo, "web/public/keepsafe.wasm")));
  peerBinary = join(mkdtempSync(join(tmpdir(), "keepsafe-peer-")), "peer");
  execFileSync("go", ["build", "-o", peerBinary, "./internal/transport/testdata/peer"], { cwd: repo });
  const [privateHex, publicHex] = new TextDecoder().decode(peer(["keypair"])).trim().split("\n");
  privateKey = privateHex;
  publicKey = new Uint8Array(Buffer.from(publicHex, "hex"));
}, 120_000);

afterEach(() => vi.unstubAllGlobals());

function peer(args: (string | number)[], input: Uint8Array = new Uint8Array()): Uint8Array<ArrayBuffer> {
  return new Uint8Array(execFileSync(peerBinary, args.map(String), { input, maxBuffer: 64 << 20 }));
}

/** A fake Gateway: answers handle(path, method, plaintext body), sealing for the session. */
function gateway(handle: (method: string, path: string, body: Uint8Array, headers: Headers) => Response | object | null) {
  const secrets = new Map<string, string>();
  const calls: string[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit = {}) => {
    const method = init.method ?? "GET";
    const headers = new Headers(init.headers);
    const body = new Uint8Array((init.body as Uint8Array | undefined) ?? []);
    calls.push(`${method} ${path}`);
    if (path === "/session" && method === "POST") {
      const id = `s${secrets.size + 1}`;
      secrets.set(id, Buffer.from(peer(["unwrap-session-secret", privateKey, "owner@example.com"], body)).toString("hex"));
      return new Response(id, { status: 201 });
    }
    const secret = secrets.get(headers.get("X-Keepsafe-Session") ?? "");
    if (!secret) return new Response("no session", { status: 401 });
    const requestID = headers.get("X-Keepsafe-Request") ?? "";
    const plaintext = path.startsWith("/uploads/") || method === "GET" ? body : peer(["open-request", secret, requestID, method, path], body);
    const answer = handle(method, path, method === "PATCH" ? peer(["open-upload-part", secret, path.slice(9), headers.get("Upload-Offset")!], body) : plaintext, headers);
    if (answer instanceof Response) return answer;
    if (answer === null) return new Response(null, { status: 204 });
    return new Response(peer(["seal-response", secret, requestID, method, path], new TextEncoder().encode(JSON.stringify(answer))));
  });
  return { calls, forget: () => secrets.clear() };
}

const newSession = () => new Session({ crypto, identity: "owner@example.com", csrf: "token" }, publicKey);

describe("Session", () => {
  it("seals a call and reopens a session the Gateway lost", async () => {
    const fake = gateway((method, path, body) => {
      expect(JSON.parse(new TextDecoder().decode(body))).toEqual({ cursor: null, limit: 1000 });
      return { entries: [{ id: "e1", name: "report.pdf" }], cursor: null };
    });
    const session = newSession();
    await session.open();
    fake.forget(); // a Gateway restart
    expect(await session.list("/entries/root/children")).toEqual([{ id: "e1", name: "report.pdf" }]);
    expect(fake.calls).toEqual(["POST /session", "POST /entries/root/children", "POST /session", "POST /entries/root/children"]);
  });

  it("resumes an upload from the Gateway's offset after a Part fails", async () => {
    const file = new Uint8Array(UPLOAD_PART_SIZE + 10).map((_, i) => i % 251);
    const received: Uint8Array[] = [];
    let failed = false;
    gateway((method, path, body, headers) => {
      if (method === "POST") return { upload: "u1", entry: "e1" };
      if (method === "HEAD") return new Response(null, { status: 204, headers: { "Upload-Offset": String(UPLOAD_PART_SIZE) } });
      const offset = Number(headers.get("Upload-Offset"));
      if (offset > 0 && !failed) {
        failed = true;
        return new Response("storage hiccup", { status: 502 });
      }
      received.push(body);
      return new Response(null, { status: 204, headers: { "Upload-Offset": String(offset + body.length) } });
    });
    const session = newSession();
    await session.open();
    const progress: number[] = [];
    const created = await session.upload(new Blob([file]), { parent: "", name: "big.bin", size: file.length, on_clash: "" }, (sent) => progress.push(sent));

    expect(created.entry).toBe("e1");
    expect(Buffer.concat(received).equals(Buffer.from(file))).toBe(true);
    expect(progress).toEqual([UPLOAD_PART_SIZE, file.length]);
  });
});
