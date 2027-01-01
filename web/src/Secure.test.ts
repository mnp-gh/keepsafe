import { describe, expect, it, vi } from "vitest";
import type { Session } from "./gateway";
import { phraseCFirst } from "./Secure";

describe("phrase C before a secure Compartment", () => {
  it("asks the Gateway for phrase C once per action, and only when there is none", async () => {
    const newKeyC = vi.fn(async () => "c1 words\nc2 words");
    const session = { newKeyC } as unknown as Session;

    const making = phraseCFirst(session, undefined);
    expect(newKeyC).toHaveBeenCalledTimes(1);
    await expect(making).resolves.toBe("c1 words\nc2 words");

    expect(phraseCFirst(session, "closed")).toBe("open");
    expect(phraseCFirst(session, "open")).toBeUndefined();
    expect(newKeyC).toHaveBeenCalledTimes(1);

    phraseCFirst(session, undefined);
    expect(newKeyC).toHaveBeenCalledTimes(2);
  });
});
