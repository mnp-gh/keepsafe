import { describe, expect, it } from "vitest";
import { open, seal } from "./passkey";

const bytes = (fill: number, size = 32) => new Uint8Array(size).fill(fill);

describe("passkey sealing", () => {
  it("opens what it sealed, under the same secret and credential only", async () => {
    const phrase = "abandon ability able about above absent absorb abstract absurd abuse access accident";
    const sealed = await seal(bytes(1), bytes(2, 16), phrase);
    expect(await open(bytes(1), bytes(2, 16), sealed)).toBe(phrase);
    await expect(open(bytes(9), bytes(2, 16), sealed)).rejects.toThrow();
    await expect(open(bytes(1), bytes(3, 16), sealed)).rejects.toThrow();
  });

  it("uses a fresh nonce each time", async () => {
    const [a, b] = await Promise.all([seal(bytes(1), bytes(2, 16), "same"), seal(bytes(1), bytes(2, 16), "same")]);
    expect(a).not.toEqual(b);
  });
});
