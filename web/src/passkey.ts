// Passkey Unlock (ADR-0013): the Recovery Phrase sealed in this browser under
// a key derived from a passkey's PRF secret. The Gateway keeps the sealed
// record and can't open it; a passkey tap gives the phrase back, and it then
// Unlocks exactly as a typed one does.
import type { Session } from "./gateway";

/** The record the Gateway keeps, as GET /unlock-passkey answers it (base64 fields). */
export interface PasskeyRecord {
  credential: string;
  salt: string;
  sealed: string;
}

/** Thrown when the passkey's provider gives no PRF secret, so it can't seal anything. */
export class NoPRFError extends Error {
  constructor() {
    super("This passkey can't unlock Keepsafe: its passkey manager doesn't support the PRF extension.");
  }
}

const INFO = new TextEncoder().encode("keepsafe/v1/passkey-unlock");
const NONCE_SIZE = 12;

/** Whether this browser can ask a passkey for a PRF secret at all. */
export const browserSupportsPasskeys = () => typeof PublicKeyCredential !== "undefined" && !!navigator.credentials;

/** Makes a passkey, seals phrase under its PRF secret, and stores the record; the Gateway checks the phrase. */
export async function setUp(session: Session, identity: string, phrase: string): Promise<void> {
  const salt = random(32);
  const created = (await navigator.credentials.create({
    publicKey: {
      rp: { name: "Keepsafe", id: location.hostname },
      user: { id: random(16), name: identity, displayName: identity },
      challenge: random(32),
      pubKeyCredParams: [
        { type: "public-key", alg: -7 },
        { type: "public-key", alg: -257 },
      ],
      authenticatorSelection: { residentKey: "required", userVerification: "required" },
      extensions: { prf: { eval: { first: salt } } },
    },
  })) as PublicKeyCredential | null;
  if (!created) throw new NoPRFError();
  const credential = new Uint8Array(created.rawId);
  const prf = created.getClientExtensionResults().prf;
  if (!prf?.enabled) throw new NoPRFError();
  // Some providers only give the secret on a sign-in, not when making the passkey.
  const secret = prf.results?.first ? bytesOf(prf.results.first) : await prfSecret(credential, salt);
  const record = { credential: base64(credential), salt: base64(salt), sealed: base64(await seal(secret, credential, phrase)) };
  await session.call("PUT", "/unlock-passkey", { ...record, phrase });
}

/** Asks the passkey for its secret and opens the Recovery Phrase in record. */
export async function openPhrase(record: PasskeyRecord): Promise<string> {
  const credential = fromBase64(record.credential);
  return open(await prfSecret(credential, fromBase64(record.salt)), credential, fromBase64(record.sealed));
}

async function prfSecret(credential: Uint8Array<ArrayBuffer>, salt: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
  const assertion = (await navigator.credentials.get({
    publicKey: {
      challenge: random(32), // nothing checks the signature; the PRF secret is what opens the record
      rpId: location.hostname,
      allowCredentials: [{ type: "public-key", id: credential }],
      userVerification: "required",
      extensions: { prf: { eval: { first: salt } } },
    },
  })) as PublicKeyCredential | null;
  const first = assertion?.getClientExtensionResults().prf?.results?.first;
  if (!first) throw new NoPRFError();
  return bytesOf(first);
}

/** Seals phrase under secret: HKDF-SHA256 to an AES-256-GCM key, the credential ID as associated data. */
export async function seal(secret: Uint8Array<ArrayBuffer>, credential: Uint8Array<ArrayBuffer>, phrase: string): Promise<Uint8Array<ArrayBuffer>> {
  const nonce = random(NONCE_SIZE);
  const key = await aesKey(secret);
  const ciphertext = await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: credential }, key, new TextEncoder().encode(phrase));
  const sealed = new Uint8Array(NONCE_SIZE + ciphertext.byteLength);
  sealed.set(nonce);
  sealed.set(new Uint8Array(ciphertext), NONCE_SIZE);
  return sealed;
}

/** Opens what seal made; a wrong secret or credential throws. */
export async function open(secret: Uint8Array<ArrayBuffer>, credential: Uint8Array<ArrayBuffer>, sealed: Uint8Array<ArrayBuffer>): Promise<string> {
  const key = await aesKey(secret);
  const plaintext = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: sealed.subarray(0, NONCE_SIZE), additionalData: credential },
    key,
    sealed.subarray(NONCE_SIZE),
  );
  return new TextDecoder().decode(plaintext);
}

async function aesKey(secret: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  const ikm = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
  return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: INFO }, ikm, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

function random(size: number): Uint8Array<ArrayBuffer> {
  return crypto.getRandomValues(new Uint8Array(size));
}

function bytesOf(source: BufferSource): Uint8Array<ArrayBuffer> {
  return source instanceof ArrayBuffer ? new Uint8Array(source) : new Uint8Array(source.buffer.slice(source.byteOffset, source.byteOffset + source.byteLength) as ArrayBuffer);
}

function base64(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

function fromBase64(text: string): Uint8Array<ArrayBuffer> {
  return Uint8Array.from(atob(text), (char) => char.charCodeAt(0));
}
