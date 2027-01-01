import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ObsignetCrypto } from "./crypto/obsignet";
import { serve } from "./crypto/serve";
import type { Session } from "./gateway";
import { OldRecordError, addPhraseB, boundTo, openPhrase, setUp, userIDOf, type PasskeyRecord } from "./passkey";

const bytes = (fill: number, size = 32) => new Uint8Array(size).fill(fill);
const unlockKey = bytes(9, 64);
let obsignet: ObsignetCrypto;

beforeAll(async () => {
  const { port1, port2 } = new MessageChannel();
  serve(port2);
  obsignet = await ObsignetCrypto.load(readFileSync(join(import.meta.dirname, "../public/obsignet.wasm")), port1);
}, 60_000);

/**
 * A passkey manager holding one passkey: it keeps the user ID it was given,
 * and gives a PRF secret only if prf is set, as Bitwarden doesn't.
 */
function manager(prf?: Uint8Array) {
  let userID: Uint8Array | undefined;
  const results = (salt?: unknown) => ({ prf: prf ? { enabled: true, ...(salt ? { results: { first: prf } } : {}) } : undefined });
  const credentials = {
    create: vi.fn(async ({ publicKey }: { publicKey: PublicKeyCredentialCreationOptions }) => {
      userID = new Uint8Array(publicKey.user.id as Uint8Array);
      return { rawId: bytes(2, 16).buffer, getClientExtensionResults: () => results() };
    }),
    get: vi.fn(async ({ publicKey }: { publicKey: PublicKeyCredentialRequestOptions }) => ({
      response: { userHandle: userID!.buffer },
      getClientExtensionResults: () => results(publicKey.extensions?.prf),
    })),
  };
  vi.stubGlobal("navigator", { credentials });
  vi.stubGlobal("location", { hostname: "drive.example.com" });
  vi.stubGlobal("fetch", async () => new Response(unlockKey));
  return credentials;
}

/** A session that records the one PUT it makes. */
function session(identity = "owner@example.com") {
  const send = vi.fn(async () => undefined);
  return { session: { identity, crypto: obsignet, send } as unknown as Session, saved: () => (send.mock.calls.at(-1) as unknown as [string, string, PasskeyRecord & { phrase: string }])[2] };
}

describe("Passkey Unlock", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("works with the user ID alone, as with Bitwarden", async () => {
    manager();
    const { session: s, saved } = session();
    await setUp(s, "phrase a\nphrase b");
    const record = saved();
    expect([record.v, record.secret, record.salt, record.phrase]).toEqual([4, "user-id", undefined, "phrase a\nphrase b"]);
    expect(await openPhrase(obsignet, record, "owner@example.com", unlockKey)).toBe("phrase a\nphrase b");
    await expect(openPhrase(obsignet, record, "guest@example.com", unlockKey)).rejects.toThrow();
    await expect(openPhrase(obsignet, record, "owner@example.com", bytes(8, 64))).rejects.toThrow();
  });

  it("adds the PRF secret when the manager gives one", async () => {
    manager(bytes(5));
    const { session: s, saved } = session();
    await setUp(s, "phrase a");
    const record = saved();
    expect([record.secret, record.salt?.length]).toEqual(["prf", 44]);
    expect(await openPhrase(obsignet, record, "owner@example.com", unlockKey)).toBe("phrase a");

    const userID = await userIDOf(record);
    const replaced = manager(bytes(6)); // a new passkey with the same user ID, but another PRF secret
    await setUp(s, "phrase a", userID);
    expect(new Uint8Array(replaced.create.mock.calls[0][0].publicKey.user.id as Uint8Array)).toEqual(userID);
    await expect(openPhrase(obsignet, record, "owner@example.com", unlockKey)).rejects.toThrow();
  });

  it("re-seals over phrase A and the new phrase B", async () => {
    manager();
    const { session: s, saved } = session();
    await setUp(s, "phrase a");
    await addPhraseB(s, saved(), "phrase b");
    expect(await openPhrase(obsignet, saved(), "owner@example.com", unlockKey)).toBe("phrase a\nphrase b");
  });

  it("refuses a record from before #248", async () => {
    manager();
    const old = { v: 3, secret: "prf", credential: "AA==", salt: "AA==", sealed: "AA==" } as PasskeyRecord;
    await expect(openPhrase(obsignet, old, "owner@example.com", unlockKey)).rejects.toThrow(OldRecordError);
  });

  it("can't be fooled by moving bytes between the bound parts", () => {
    expect(boundTo(new Uint8Array([1, 2]), "x", bytes(7))).not.toEqual(boundTo(new Uint8Array([1]), "\u0002x", bytes(7)));
  });
});
