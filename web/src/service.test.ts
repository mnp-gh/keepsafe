import { describe, expect, it } from "vitest";
import { serviceOf } from "./gateway";

describe("serviceOf", () => {
  it("names the service an account signs in to", () => {
    expect(serviceOf("drive")).toBe("Google");
    expect(serviceOf("koofr")).toBe("Koofr");
    expect(serviceOf("telegram")).toBe("Telegram");
    expect(serviceOf(undefined)).toBe("Telegram");
  });
});
