import { afterEach, describe, expect, it, vi } from "vitest";
import type { Session } from "./gateway";
import { boundTo, finishUpgrade, open, openPhrase, seal } from "./passkey";

const bytes = (fill: number, size = 32) => new Uint8Array(size).fill(fill);

describe("passkey sealing", () => {
  it("opens what it sealed, under the same secret and credential only", async () => {
    const phrase = "abandon ability able about above absent absorb abstract absurd abuse access accident";
    const sealed = await seal(bytes(1), bytes(2, 16), phrase);
    expect(await open(bytes(1), bytes(2, 16), sealed)).toBe(phrase);
    await expect(open(bytes(9), bytes(2, 16), sealed)).rejects.toThrow();
    await expect(open(bytes(1), bytes(3, 16), sealed)).rejects.toThrow();
  });

  it("binds a v2 record to its credential, identity and drive", async () => {
    const bound = boundTo(bytes(2, 16), "owner@example.com", bytes(7));
    const sealed = await seal(bytes(1), bound, "phrase");
    expect(await open(bytes(1), boundTo(bytes(2, 16), "owner@example.com", bytes(7)), sealed)).toBe("phrase");
    for (const other of [boundTo(bytes(3, 16), "owner@example.com", bytes(7)), boundTo(bytes(2, 16), "guest@example.com", bytes(7)), boundTo(bytes(2, 16), "owner@example.com", bytes(8)), bytes(2, 16)]) {
      await expect(open(bytes(1), other, sealed)).rejects.toThrow();
    }
  });

  it("can't be fooled by moving bytes between the bound parts", () => {
    expect(boundTo(new Uint8Array([1, 2]), "x", bytes(7))).not.toEqual(boundTo(new Uint8Array([1]), "\u0002x", bytes(7)));
  });

  it("uses a fresh nonce each time", async () => {
    const [a, b] = await Promise.all([seal(bytes(1), bytes(2, 16), "same"), seal(bytes(1), bytes(2, 16), "same")]);
    expect(a).not.toEqual(b);
  });
});

describe("an old passkey record", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("still opens, and is re-sealed bound to identity and drive once Unlocked", async () => {
    const secret = bytes(1);
    vi.stubGlobal("navigator", { credentials: { get: async () => ({ getClientExtensionResults: () => ({ prf: { results: { first: secret } } }) }) } });
    vi.stubGlobal("location", { hostname: "drive.example.com" });
    const credential = bytes(2, 16);
    const b64 = (data: Uint8Array) => btoa(String.fromCharCode(...data));
    const old = { credential: b64(credential), salt: b64(bytes(4)), sealed: b64(await seal(secret, credential, "the phrase")) };
    const unlockKey = bytes(9, 64);

    expect(await openPhrase(old, "owner@example.com", unlockKey)).toBe("the phrase");
    const call = vi.fn(async () => null);
    await finishUpgrade({ call } as unknown as Session);
    const [method, path, body] = call.mock.calls[0] as unknown as [string, string, { v: number; sealed: string; phrase: string }];
    expect([method, path, body.v, body.phrase]).toEqual(["PUT", "/unlock-passkey", 2, "the phrase"]);
    expect(await openPhrase({ ...old, v: 2, sealed: body.sealed }, "owner@example.com", unlockKey)).toBe("the phrase");
    await expect(openPhrase({ ...old, v: 2, sealed: body.sealed }, "guest@example.com", unlockKey)).rejects.toThrow();

    call.mockClear();
    await finishUpgrade({ call } as unknown as Session);
    expect(call).not.toHaveBeenCalled(); // only once
  });
});
