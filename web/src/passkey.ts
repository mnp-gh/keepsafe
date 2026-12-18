// Passkey Unlock (ADR-0013): the Recovery Phrase sealed in this browser under
// a key derived from a passkey's PRF secret. The Gateway keeps the sealed
// record and can't open it; a passkey tap gives the phrase back, and it then
// Unlocks exactly as a typed one does.
import { unlockKey, type Session } from "./gateway";

/**
 * The record the Gateway keeps, as GET /unlock-passkey answers it (base64
 * fields). v 2 is bound to the identity and drive too (#206); a record
 * without v is bound to its credential ID only.
 */
export interface PasskeyRecord {
  v?: number;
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
const BOUND_LABEL = new TextEncoder().encode("keepsafe/v2/passkey-unlock-bound");
const NONCE_SIZE = 12;

/** Whether this browser can ask a passkey for a PRF secret at all. */
export const browserSupportsPasskeys = () => typeof PublicKeyCredential !== "undefined" && !!navigator.credentials;

/**
 * Makes a passkey, seals phrase under its PRF secret, and stores the record;
 * the Gateway checks the phrase. Its user ID is the same for this identity
 * and drive every time, so replacing it overwrites the old passkey (#206).
 */
export async function setUp(session: Session, identity: string, phrase: string): Promise<void> {
  const salt = random(32);
  const drive = await sha256(await unlockKey());
  const created = (await navigator.credentials.create({
    publicKey: {
      rp: { name: "Keepsafe", id: location.hostname },
      user: { id: (await sha256(concat(new TextEncoder().encode(identity), new Uint8Array([0]), drive))).slice(0, 16), name: identity, displayName: identity },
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
  await save(session, credential, salt, secret, boundTo(credential, identity, drive), phrase);
}

async function save(session: Session, credential: Uint8Array, salt: Uint8Array, secret: Uint8Array<ArrayBuffer>, bound: Uint8Array<ArrayBuffer>, phrase: string) {
  // v3 holds both Recovery Phrases, A then B (#246).
  const record: PasskeyRecord = { v: phrase.split(/\s+/).length > 24 ? 3 : 2, credential: base64(credential), salt: base64(salt), sealed: base64(await seal(secret, bound, phrase)) };
  await session.call("PUT", "/unlock-passkey", { ...record, phrase });
}

// upgrade re-seals a record that only had its credential ID bound, once the
// Gateway is Unlocked and a session can save it.
let upgrade: ((session: Session) => Promise<void>) | undefined;

/**
 * Asks the passkey for its secret and opens the Recovery Phrase in record,
 * for identity on the drive whose Unlock Key is unlockKeyBytes.
 */
export async function openPhrase(record: PasskeyRecord, identity: string, unlockKeyBytes: Uint8Array<ArrayBuffer>): Promise<string> {
  const credential = fromBase64(record.credential);
  const salt = fromBase64(record.salt);
  const secret = await prfSecret(credential, salt);
  const bound = boundTo(credential, identity, await sha256(unlockKeyBytes));
  if (record.v === 2) return open(secret, bound, fromBase64(record.sealed));
  const phrase = await open(secret, credential, fromBase64(record.sealed));
  upgrade = (session) => save(session, credential, salt, secret, bound, phrase);
  return phrase;
}

/**
 * Re-seals record, which holds phrase A only, to hold A and the new phrase B
 * (#265): one passkey tap opens A, and the same passkey seals both.
 */
export async function addPhraseB(session: Session, record: PasskeyRecord, phraseB: string): Promise<void> {
  const credential = fromBase64(record.credential);
  const salt = fromBase64(record.salt);
  const unlockKeyBytes = await unlockKey();
  const secret = await prfSecret(credential, salt);
  const bound = boundTo(credential, session.identity, await sha256(unlockKeyBytes));
  const phraseA = record.v === 2 ? await open(secret, bound, fromBase64(record.sealed)) : await open(secret, credential, fromBase64(record.sealed));
  await save(session, credential, salt, secret, bound, phraseA + "\n" + phraseB);
}

/** Re-seals the record openPhrase just opened the old way, if it did; call it once Unlocked. */
export async function finishUpgrade(session: Session): Promise<void> {
  const pending = upgrade;
  upgrade = undefined;
  await pending?.(session);
}

/** What a v2 record is bound to: its credential ID, the identity and the drive's Unlock Key hash, each length-prefixed. */
export function boundTo(credential: Uint8Array, identity: string, drive: Uint8Array): Uint8Array<ArrayBuffer> {
  return concat(BOUND_LABEL, ...[credential, new TextEncoder().encode(identity), drive].flatMap((part) => [new Uint8Array([part.length >> 8, part.length & 0xff]), part]));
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

/** Seals phrase under secret: HKDF-SHA256 to an AES-256-GCM key, bound (boundTo, or a v1 credential ID) as associated data. */
export async function seal(secret: Uint8Array<ArrayBuffer>, bound: Uint8Array<ArrayBuffer>, phrase: string): Promise<Uint8Array<ArrayBuffer>> {
  const nonce = random(NONCE_SIZE);
  const key = await aesKey(secret);
  const ciphertext = await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce, additionalData: bound }, key, new TextEncoder().encode(phrase));
  const sealed = new Uint8Array(NONCE_SIZE + ciphertext.byteLength);
  sealed.set(nonce);
  sealed.set(new Uint8Array(ciphertext), NONCE_SIZE);
  return sealed;
}

/** Opens what seal made; a wrong secret or binding throws. */
export async function open(secret: Uint8Array<ArrayBuffer>, bound: Uint8Array<ArrayBuffer>, sealed: Uint8Array<ArrayBuffer>): Promise<string> {
  const key = await aesKey(secret);
  const plaintext = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: sealed.subarray(0, NONCE_SIZE), additionalData: bound },
    key,
    sealed.subarray(NONCE_SIZE),
  );
  return new TextDecoder().decode(plaintext);
}

async function aesKey(secret: Uint8Array<ArrayBuffer>): Promise<CryptoKey> {
  const ikm = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey"]);
  return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(), info: INFO }, ikm, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

async function sha256(data: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
  return new Uint8Array(await crypto.subtle.digest("SHA-256", data));
}

function concat(...parts: Uint8Array[]): Uint8Array<ArrayBuffer> {
  const joined = new Uint8Array(parts.reduce((total, part) => total + part.length, 0));
  let at = 0;
  for (const part of parts) joined.set(part, (at += part.length) - part.length);
  return joined;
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
