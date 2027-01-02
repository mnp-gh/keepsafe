// Runs Session against a fake Gateway whose crypto is the Gateway's own Go
// code (internal/transport/testdata/peer), to check sealed calls, a lost
// session and an Upload Part that fails.
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ObsignetCrypto, UPLOAD_PART_SIZE } from "./crypto/obsignet";
import { serve } from "./crypto/serve";
import * as api from "./api";
import { folderMaker } from "./api";
import { Cancelled, Session, alreadyThere, byteBudget, clutter, folderFinder } from "./gateway";
import { plaintext, protect, unlockFile } from "./protection";

const repo = join(import.meta.dirname, "../..");
let crypto: ObsignetCrypto;
let peerBinary: string;
let privateKey: string;
let publicKey: Uint8Array<ArrayBuffer>;

beforeAll(async () => {
  crypto = await ObsignetCrypto.load(readFileSync(join(repo, "web/public/obsignet.wasm")), channel());
  peerBinary = join(mkdtempSync(join(tmpdir(), "obsignet-peer-")), "peer");
  execFileSync("go", ["build", "-o", peerBinary, "./internal/transport/testdata/peer"], { cwd: repo });
  const [privateHex, publicHex] = new TextDecoder().decode(peer(["keypair"])).trim().split("\n");
  privateKey = privateHex;
  publicKey = new Uint8Array(Buffer.from(publicHex, "hex"));
}, 120_000);

afterEach(() => vi.unstubAllGlobals());

/** Node has no Web Worker, so the wasm is served in-process over a MessageChannel. */
function channel() {
  const { port1, port2 } = new MessageChannel();
  serve(port2);
  return port1;
}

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
    const secret = secrets.get(headers.get("X-Obsignet-Session") ?? "");
    if (!secret) return new Response("no session", { status: 401 });
    const requestID = headers.get("X-Obsignet-Request") ?? "";
    const opened = path.startsWith("/uploads/") || method === "GET" ? body : peer(["open-request", secret, requestID, method, path], body);
    const answer = handle(method, path, method === "PATCH" ? peer(["open-upload-part", secret, path.slice(9), headers.get("Upload-Offset")!], body) : opened, headers);
    if (answer instanceof Response) return answer;
    if (answer === null) return new Response(null, { status: 204 });
    return new Response(peer(["seal-response", secret, requestID, method, path], new TextEncoder().encode(JSON.stringify(answer))));
  });
  return { calls, forget: () => secrets.clear(), secret: (headers: Headers) => secrets.get(headers.get("X-Obsignet-Session") ?? "")! };
}

const newSession = () => new Session({ crypto, identity: "owner@example.com", role: "owner", csrf: "token" }, publicKey);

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

  it("answers call with the opened body and send with nothing, and fails a call that gets no body", async () => {
    gateway((method, path) => (path === "/entries/e1/versions" ? { versions: [{ id: "v1" }] } : null));
    const session = newSession();
    await session.open();
    expect(await session.call("GET", "/entries/e1/versions")).toEqual({ versions: [{ id: "v1" }] });
    expect(await session.send("POST", "/entries/e1/purge")).toBeUndefined();
    await expect(session.call("POST", "/entries/e1/purge")).rejects.toThrow("POST /entries/e1/purge answered with no body");
  });

  it("scopes calls to a Compartment while sharing one session", async () => {
    const fake = gateway(() => ({ entries: [], cursor: null }));
    const session = newSession();
    await session.open();
    await session.in("c1").list("/entries/root/children");
    await session.in().list("/entries/root/children");
    expect(fake.calls).toEqual(["POST /session", "POST /compartments/c1/entries/root/children", "POST /entries/root/children"]);
  });

  it("seals a secure Compartment's calls in suite 2 with its own handoff, and runs it again after a Close", async () => {
    const [privateKeys, publicKeys] = new TextDecoder().decode(peer(["keypair", "2"])).trim().split("\n");
    let sessionSecret = "";
    let secureSecret = "";
    let forgetOnce = false;
    const calls: string[] = [];
    vi.stubGlobal("fetch", async (path: string, init: RequestInit = {}) => {
      const method = init.method ?? "GET";
      const headers = new Headers(init.headers);
      const body = new Uint8Array((init.body as Uint8Array | undefined) ?? []);
      const secure = headers.get("X-Obsignet-Secure") === "1";
      calls.push(`${method} ${path}${secure ? " secure" : ""}`);
      if (path === "/session") {
        sessionSecret = Buffer.from(peer(["unwrap-session-secret", privateKeys, "owner@example.com"], body)).toString("hex");
        return new Response("s1", { status: 201 });
      }
      const requestID = headers.get("X-Obsignet-Request")!;
      if (path === "/secure/keys") {
        const { handoff } = JSON.parse(new TextDecoder().decode(peer(["open-request", sessionSecret, requestID, method, path], body)));
        secureSecret = Buffer.from(peer(["open-secure-handoff", privateKeys, "owner@example.com"], Buffer.from(handoff, "base64"))).toString("hex");
        return new Response(null, { status: 204 });
      }
      if (!secure || forgetOnce) {
        forgetOnce = false;
        return new Response("seal it with a secure transport secret", { status: 428 });
      }
      expect(body[1]).toBe(2); // the seal header's suite
      peer(["open-request", secureSecret, requestID, method, path], body);
      const answer = new TextEncoder().encode(JSON.stringify({ entries: [{ id: "e1", name: "diary.txt" }], cursor: null }));
      return new Response(peer(["seal-response", secureSecret, requestID, method, path], answer));
    });
    const session = new Session({ crypto, identity: "owner@example.com", role: "owner", csrf: "token" }, new Uint8Array(Buffer.from(publicKeys, "hex")));
    await session.open();
    session.knowSecure([{ id: "c1", name: "Diaries", guests: [], size: 0, versions_size: 0, secure: true }]);

    expect(await session.in("c1").list("/entries/root/children")).toEqual([{ id: "e1", name: "diary.txt" }]);
    forgetOnce = true; // closed and opened again elsewhere: the Gateway forgot this session's secret
    await session.in("c1").list("/entries/root/children");
    expect(calls).toEqual([
      "POST /session",
      "POST /secure/keys",
      "POST /compartments/c1/entries/root/children secure",
      "POST /compartments/c1/entries/root/children secure",
      "POST /secure/keys",
      "POST /compartments/c1/entries/root/children secure",
    ]);
  });

  it("knows a file already there by name and size, listing each folder once", async () => {
    const fake = gateway(() => ({
      entries: [
        { id: "e1", name: "IMG_0001.HEIC", folder: false, size: 2048 },
        { id: "e2", name: "Caf\u00e9.jpg", folder: false, size: 10 },
        { id: "f1", name: "IMG_0002.HEIC", folder: true, size: 4096 },
      ],
      cursor: null,
    }));
    const session = newSession();
    await session.open();
    const there = alreadyThere(session);
    expect(await there("root", "IMG_0001.HEIC", 2048)).toBe(true);
    expect(await there("root", "IMG_0001.HEIC", 2049)).toBe(false); // same name, other size: still asked about
    expect(await there("root", "Cafe\u0301.jpg", 10)).toBe(true); // the same name, decomposed
    expect(await there("root", "IMG_0002.HEIC", 4096)).toBe(false); // a folder isn't the file
    expect(fake.calls.filter((call) => call.includes("children"))).toEqual(["POST /entries/root/children"]);
  });

  it("shows each page of a listing as it comes, the last one whole", async () => {
    gateway((method, path, body) => {
      const { cursor } = JSON.parse(new TextDecoder().decode(body));
      const page = (n: number) => Array.from({ length: 2 }, (_, i) => ({ id: `e${n}${i}`, name: `f${n}${i}`, folder: false, size: 1 }));
      return cursor ? { entries: page(2), cursor: null } : { entries: page(1), cursor: "next", size: 4 };
    });
    const session = newSession();
    await session.open();
    const seen: { count: number; partial?: boolean }[] = [];
    const listed = await session.listing("/entries/root/children", (sofar) => seen.push({ count: sofar.entries.length, partial: sofar.partial }));
    expect(seen).toEqual([{ count: 2, partial: true }]);
    expect(listed.entries).toHaveLength(4);
    expect(listed.partial).toBeUndefined();
  });

  it("makes a picked folder's subfolders once, reusing one already there", async () => {
    const fake = gateway((method, path, body) => {
      if (path === "/entries/root/children") return { entries: [{ id: "photos", name: "Photos", folder: true, size: 0 }], cursor: null };
      if (path.endsWith("/children")) return { entries: [], cursor: null };
      const { name } = JSON.parse(new TextDecoder().decode(body));
      return { entry: `${path.split("/")[2]}>${name}`, name };
    });
    const session = newSession();
    await session.open();
    const folders = folderMaker(session);
    expect(await folders("", ["Photos", "2024", "Trip"])).toBe("photos>2024>Trip");
    expect(await folders("", ["Photos", "2024"])).toBe("photos>2024");
    expect(fake.calls.filter((call) => call !== "POST /session")).toEqual([
      "POST /entries/root/children",
      "POST /entries/photos/children",
      "POST /entries/photos/folders",
      "POST /entries/photos>2024/children",
      "POST /entries/photos>2024/folders",
    ]);
    expect(["IMG_1.HEIC", ".DS_Store", "._IMG_1.HEIC", "Thumbs.db"].filter((name) => !clutter(name))).toEqual(["IMG_1.HEIC"]);
  });

  it("finds a picked folder's subfolders without making any, listing each folder once", async () => {
    const fake = gateway((_method, path) => {
      if (path === "/entries/root/children") return { entries: [{ id: "photos", name: "Photos", folder: true, size: 0 }], cursor: null };
      if (path === "/entries/photos/children") return { entries: [{ id: "y2024", name: "2024", folder: true, size: 0 }], cursor: null };
      return { entries: [], cursor: null };
    });
    const session = newSession();
    await session.open();
    const find = folderFinder(session);
    expect(await find("", [])).toBe("");
    expect(await find("", ["Photos", "2024"])).toBe("y2024");
    expect(await find("", ["Photos", "2023", "Trip"])).toBeNull();
    expect(await find("", ["Videos"])).toBeNull();
    expect(fake.calls.filter((call) => call !== "POST /session")).toEqual(["POST /entries/root/children", "POST /entries/photos/children"]);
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

  it("lets uploads in while their bytes fit, and one alone whatever its size", async () => {
    const budget = byteBudget(48);
    const started: string[] = [];
    const go = (name: string, weight: number) => budget.take(weight).then(() => started.push(name));
    await go("video 1", 16);
    await go("video 2", 16);
    await go("photo", 10);
    const third = go("video 3", 16); // 42 + 16 > 48: waits
    await Promise.resolve();
    expect(started).toEqual(["video 1", "video 2", "photo"]);
    budget.give(16);
    await third;
    expect(started).toEqual(["video 1", "video 2", "photo", "video 3"]);
    budget.give(16), budget.give(10), budget.give(16);
    await go("huge", 100); // nothing else in flight
    expect(started.at(-1)).toBe("huge");
  });

  it("deletes a half-sent upload when cancelled, sending no more Parts", async () => {
    const file = new Uint8Array(UPLOAD_PART_SIZE + 10).map((_, i) => i % 251);
    const stop = new AbortController();
    const fake = gateway((method, path, body, headers) => {
      if (method === "POST") return { upload: "u1", entry: "e1" };
      if (method === "DELETE") return new Response(null, { status: 204 });
      stop.abort(); // the Owner cancels while the first Part is on its way
      return new Response(null, { status: 204, headers: { "Upload-Offset": String(Number(headers.get("Upload-Offset")) + body.length) } });
    });
    const session = newSession();
    await session.open();
    const upload = session.upload(new Blob([file]), { parent: "", name: "big.bin", size: file.length, on_clash: "" }, () => {}, undefined, stop.signal);
    await expect(upload).rejects.toBeInstanceOf(Cancelled);
    expect(fake.calls.filter((call) => call !== "POST /session")).toEqual(["POST /uploads", "PATCH /uploads/u1", "DELETE /uploads/u1"]);
  });

  it("waits out a busy Gateway as often as it says so", async () => {
    const file = new Uint8Array(10).map((_, i) => i);
    let busy = 5;
    gateway((method, path, body, headers) => {
      if (method === "POST") return { upload: "u1", entry: "e1" };
      if (method === "HEAD") return new Response(null, { status: 204, headers: { "Upload-Offset": "0" } });
      if (busy-- > 0) return new Response("too many Upload Parts at once", { status: 503, headers: { "Retry-After": "0.01" } });
      return new Response(null, { status: 204, headers: { "Upload-Offset": String(Number(headers.get("Upload-Offset")) + body.length) } });
    });
    const session = newSession();
    await session.open();
    const progress: number[] = [];
    await session.upload(new Blob([file]), { parent: "", name: "a.bin", size: file.length, on_clash: "" }, (sent) => progress.push(sent));
    expect(progress).toEqual([file.length]);
  });

  it("waits for room when Staging is full, however long, and says so", async () => {
    const file = new Uint8Array(10).map((_, i) => i);
    let full = 3;
    gateway((method, path, body, headers) => {
      if (method === "POST") return { upload: "u1", entry: "e1" };
      if (method === "HEAD") return new Response(null, { status: 204, headers: { "Upload-Offset": "0" } });
      if (full-- > 0) return new Response("Staging is full", { status: 507 });
      return new Response(null, { status: 204, headers: { "Upload-Offset": String(Number(headers.get("Upload-Offset")) + body.length) } });
    });
    const waits: number[] = [];
    const realTimeout = setTimeout;
    vi.stubGlobal("setTimeout", (run: () => void, ms: number) => (waits.push(ms), realTimeout(run, 0)));
    const session = newSession();
    await session.open();
    const progress: string[] = [];
    await session.upload(new Blob([file]), { parent: "", name: "a.bin", size: file.length, on_clash: "" }, (sent, waiting) => progress.push(`${sent}${waiting ? " waiting" : ""}`));
    expect(progress).toEqual(["0 waiting", "0 waiting", "0 waiting", String(file.length)]);
    expect(waits.filter((ms) => ms === 30_000)).toHaveLength(3);
  });

  for (const secure of [false, true])
  it(`reads back any range of a protected upload, remembering its File Password${secure ? ", in suite 2" : ""}`, async () => {
    const file = new Uint8Array(UPLOAD_PART_SIZE + 100_000).map((_, i) => (i * 13) % 251);
    let stored = new Uint8Array();
    const fake = gateway((method, path, body, headers) => {
      if (method === "POST") return { upload: "u1", entry: "e1" };
      if (method === "PATCH") {
        stored = new Uint8Array([...stored, ...body]);
        return new Response(null, { status: 204, headers: { "Upload-Offset": String(stored.length) } });
      }
      const [, from, to] = headers.get("Range")!.match(/bytes=(\d+)-(\d*)/)!;
      const start = Number(from);
      const end = Math.min(stored.length, to ? Number(to) + 1 : stored.length, start + (8 << 20));
      return new Response(peer(["seal-download", fake.secret(headers), path, "v1", start], stored.subarray(start, end)), {
        headers: { "X-Obsignet-Range": `${start}-${end - 1}/${stored.length}` },
      });
    });
    const session = newSession();
    await session.open();
    const protection = await protect(session, "a long File Password", secure);
    await session.upload(new Blob([file]), { parent: "", name: "a.bin", size: 0, on_clash: "", protected: true }, () => {}, protection);

    const version = { entry: "e1", version: "v1", size: stored.length };
    const asked: boolean[] = [];
    const unlocked = await unlockFile(session, version, async (wrong) => (asked.push(wrong), null));
    expect(asked).toEqual([]); // remembered from protect
    const source = plaintext(session, version, unlocked!);
    expect(source.size).toBe(file.length);
    for (const [start, end] of [[0, 5], [70_000, 70_010], [UPLOAD_PART_SIZE - 3, file.length]]) {
      expect(new Uint8Array(await source.slice(start, end).arrayBuffer())).toEqual(file.subarray(start, end));
    }
  }, 30_000); // seals and opens over 16 MiB through the Go peer: about 5 s on CI (#231)
});

describe("api", () => {
  const answer = { id: "c9", phrase: "p", versions: [], held: {}, url: "https://google", asking: "always", scheme: {}, compartments: [], entries: [], cursor: null, failed: [], left_out: [], entry: "f1", name: "n" };
  const routes: [string, (session: Session) => Promise<unknown>, string, unknown][] = [
    ["compartments", (s) => api.compartments(s), "POST /compartments/list", null],
    ["makeCompartment", (s) => api.makeCompartment(s, "Family", false), "POST /compartments", { name: "Family", secure: false }],
    ["addGuest", (s) => api.addGuest(s, "c1", "g@example.com"), "POST /compartments/c1/guests", { email: "g@example.com" }],
    ["renameCompartment", (s) => api.renameCompartment(s, "c1", "Kin"), "POST /compartments/c1/rename", { name: "Kin" }],
    ["mirrorCompartment", (s) => api.mirrorCompartment(s, "c1", true), "PUT /compartments/c1/mirror", null],
    ["unmirrorCompartment", (s) => api.mirrorCompartment(s, "c1", false), "DELETE /compartments/c1/mirror", null],
    ["shredCompartment", (s) => api.shredCompartment(s, "c1", "Kin"), "DELETE /compartments/c1", { name: "Kin" }],
    ["closeSecure", (s) => api.closeSecure(s), "POST /secure/close", null],
    ["protection", (s) => api.protection(s), "POST /settings", null],
    ["setScheme", (s) => api.setScheme(s, { copies: 1 }, true), "PUT /settings", { scheme: { copies: 1 }, convert: true }],
    ["setAccounts", (s) => api.setAccounts(s, ["a1"]), "PUT /settings", { accounts: ["a1"] }],
    ["setAccounts with a rule", (s) => api.setAccounts(s, [], "spread"), "PUT /settings", { accounts: [], where: "spread" }],
    ["asking", (s) => api.asking(s), "POST /settings", null],
    ["setAsking", (s) => api.setAsking(s, "optional"), "PUT /settings", { asking: "optional" }],
    ["children", (s) => api.children(s, "root"), "POST /entries/root/children", { cursor: null, limit: 1000 }],
    ["trash", (s) => api.trash(s), "POST /trash", { cursor: null, limit: 1000 }],
    ["newFolder", (s) => api.newFolder(s, "root", "Photos", "keep_both"), "POST /entries/root/folders", { name: "Photos", on_clash: "keep_both" }],
    ["renameEntry", (s) => api.renameEntry(s, "e1", "b.txt", "skip"), "POST /entries/e1/rename", { name: "b.txt", on_clash: "skip" }],
    ["moveEntry", (s) => api.moveEntry(s, "e1", "f1", ""), "POST /entries/e1/move", { parent: "f1", on_clash: "" }],
    [
      "copyEntry",
      (s) => api.copyEntry(s, { compartment: "", entry: "e1" }, { compartment: "c1", parent: "" }, "keep_both"),
      "POST /copies",
      { from: { compartment: "", entry: "e1" }, to: { compartment: "c1", parent: "" }, on_clash: "keep_both" },
    ],
    ["trashEntries", (s) => api.trashEntries(s, ["e1"]), "POST /entries/trash", { entries: ["e1"] }],
    ["restoreEntries", (s) => api.restoreEntries(s, ["e1"]), "POST /entries/restore", { entries: ["e1"] }],
    ["restoreEntry", (s) => api.restoreEntry(s, "e1"), "POST /entries/e1/restore", null],
    ["purgeEntry", (s) => api.purgeEntry(s, "e1"), "POST /entries/e1/purge", null],
    ["emptyTrash", (s) => api.emptyTrash(s), "DELETE /trash", null],
    ["versions", (s) => api.versions(s, "e1"), "GET /entries/e1/versions", null],
    ["restoreVersion", (s) => api.restoreVersion(s, "e1", "v1"), "POST /entries/e1/versions/v1/restore", null],
    ["setMirror on", (s) => api.setMirror(s, "f1", true), "PUT /entries/f1/mirror", null],
    ["setMirror off", (s) => api.setMirror(s, "f1", false), "DELETE /entries/f1/mirror", null],
    ["setOneCopy", (s) => api.setOneCopy(s, "f1", true), "PUT /entries/f1/one-copy", { one_copy: true }],
    ["setArchived", (s) => api.setArchived(s, "f1", false, true), "PUT /entries/f1/archive", { archive: false, leave_archived: true }],
    ["setOneCopyWhere", (s) => api.setOneCopyWhere(s, "f1", ["gdrive-1", ""], "spread"), "PUT /entries/f1/one-copy-where", { accounts: ["gdrive-1", ""], where: "spread" }],
    ["stored", (s) => api.stored(s, "e1"), "POST /entries/e1/stored", null],
    ["opened", (s) => s.opened("e1"), "POST /entries/e1/opened", null],
    ["newKeyB", (s) => api.newKeyB(s), "POST /key-b", null],
    ["confirmKey", (s) => api.confirmKey(s, "c", { 3: "word" }), "POST /key-c/confirm", { words: { 3: "word" } }],
    ["removeUnlockPasskey", (s) => api.removeUnlockPasskey(s), "DELETE /unlock-passkey", null],
    ["removeAccount", (s) => api.removeAccount(s, "a1"), "POST /accounts/a1/remove", null],
    ["addGoogle", (s) => api.addGoogle(s, "gdrive-1", "https://back"), "POST /accounts/google", { id: "gdrive-1", redirect: "https://back" }],
    ["addKoofr", (s) => api.addKoofr(s, "koofr-1", "me@example.com", "app"), "POST /accounts", { type: "koofr", id: "koofr-1", email: "me@example.com", password: "app" }],
    ["setDraining on Telegram", (s) => api.setDraining(s, "", true), "PUT /backend/draining", { draining: true }],
    ["setDraining on an account", (s) => api.setDraining(s, "a1", true), "PUT /accounts/a1/draining", { draining: true }],
    ["setArchive", (s) => api.setArchive(s, ""), "PUT /archive", { account: "" }],
    ["setArchive to none", (s) => api.setArchive(s, null), "PUT /archive", { account: null }],
    ["setMirrorTarget", (s) => api.setMirrorTarget(s, true), "PUT /mirror-target", { archive: true }],
    ["setColdTier", (s) => api.setColdTier(s, 0, true), "PUT /cold-tier", { months: 0, leave_cold: true }],
    ["setNeverCold", (s) => api.setNeverCold(s, "f1", true), "PUT /entries/f1/never-cold", { never_cold: true }],
    ["setLimit on Telegram", (s) => api.setLimit(s, "", 5), "PUT /backend/limit", { bytes: 5 }],
    ["setLimit on an account", (s) => api.setLimit(s, "a1", 5), "PUT /accounts/a1/limit", { bytes: 5 }],
    ["renameAccount on Telegram", (s) => api.renameAccount(s, "", "TG"), "PUT /backend/name", { name: "TG" }],
    ["renameAccount on an account", (s) => api.renameAccount(s, "a1", "Box"), "PUT /accounts/a1/name", { name: "Box" }],
    ["setAccountOrder", (s) => api.setAccountOrder(s, ["a1", ""]), "PUT /accounts/order", { accounts: ["a1", ""] }],
  ];

  for (const [name, run, route, body] of routes)
    it(`${name} calls ${route}`, async () => {
      const sent: unknown[] = [];
      const fake = gateway((method, path, raw) => {
        const text = new TextDecoder().decode(raw);
        sent.push(text ? JSON.parse(text) : null);
        return answer;
      });
      const faked = fetch;
      vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => (path === "/status" ? new Response(JSON.stringify({ state: "unlocked", phrases: 2 })) : faked(path, init)));
      const session = newSession();
      await session.open();
      await run(session);
      expect(fake.calls.at(-1)).toBe(route);
      expect(sent.at(-1)).toEqual(body);
    });
});
