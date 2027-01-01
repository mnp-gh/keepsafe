// Passkey Unlock (ADR-0013, #248): the Recovery Phrases sealed in this
// browser under a key from a passkey. The key comes from the passkey's user
// ID, a random 32 bytes it was given at setup and every passkey manager
// returns at sign-in (Bitwarden included), and from its PRF secret when the
// manager gives one. The Gateway keeps the sealed record and can't open it;
// a passkey tap gives the phrases back, and they then Unlock exactly as typed
// ones do.
import type { ObsignetCrypto } from "./crypto/obsignet";
import { saveUnlockPasskey } from "./api";
import { unlockKey, type Session } from "./gateway";

/** The record the Gateway keeps, as GET /unlock-passkey answers it (base64 fields). */
export interface PasskeyRecord {
  v: number; // 4; older records no longer open
  secret: "prf" | "user-id";
  credential: string;
  salt?: string; // the PRF input, for "prf"
  sealed: string;
}

/** Thrown when a record was made before #248, so the passkey must be set up again. */
export class OldRecordError extends Error {
  constructor() {
    super("This passkey was set up before an update and no longer unlocks Obsignet. Set it up again in More.");
  }
}

/** Thrown when the passkey manager gives back no user ID, which Obsignet needs. */
export class NoUserIDError extends Error {
  constructor() {
    super("This passkey can't unlock Obsignet: its passkey manager doesn't return what Obsignet gave it.");
  }
}

const RECORD_VERSION = 4;
const USER_ID_SIZE = 32;
// Labels say keepsafe, the name before #185, on purpose: they are stored formats.
const BOUND_LABEL = new TextEncoder().encode("keepsafe/v2/passkey-unlock-bound");

/** Whether this browser can make and use passkeys at all. */
export const browserSupportsPasskeys = () => typeof PublicKeyCredential !== "undefined" && !!navigator.credentials;

/** What a passkey tap gives: its user ID, and its PRF secret if the record uses one. */
interface Tapped {
  userID: Uint8Array<ArrayBuffer>;
  prf: Uint8Array<ArrayBuffer>; // empty for "user-id"
}

/**
 * Makes a passkey, seals phrases under it and stores the record; the Gateway
 * checks the phrases. reuse is the user ID of the passkey this replaces, so a
 * manager that keeps one passkey per site and user ID overwrites it; without
 * it, the passkey gets a new random one.
 */
export async function setUp(session: Session, phrases: string, reuse?: Uint8Array<ArrayBuffer>): Promise<void> {
  const userID = reuse ?? random(USER_ID_SIZE);
  const salt = random(32);
  const created = (await navigator.credentials.create({
    publicKey: {
      rp: { name: "Obsignet", id: location.hostname },
      user: { id: userID, name: session.identity, displayName: session.identity },
      challenge: random(32),
      pubKeyCredParams: [
        { type: "public-key", alg: -7 },
        { type: "public-key", alg: -257 },
      ],
      authenticatorSelection: { residentKey: "required", userVerification: "required" },
      extensions: { prf: { eval: { first: salt } } },
    },
  })) as PublicKeyCredential | null;
  if (!created) throw new DOMException("No passkey was made", "NotAllowedError");
  const credential = new Uint8Array(created.rawId);
  const prf = created.getClientExtensionResults().prf;
  let secret: Uint8Array<ArrayBuffer> | undefined;
  if (prf?.enabled) {
    // Some managers only give the secret on a sign-in, not when making the passkey.
    secret = prf.results?.first ? bytesOf(prf.results.first) : (await tap(credential, salt)).prf;
  }
  const record: PasskeyRecord = { v: RECORD_VERSION, secret: secret?.length ? "prf" : "user-id", credential: base64(credential), sealed: "" };
  if (secret?.length) record.salt = base64(salt);
  await save(session, record, { userID, prf: secret?.length ? secret : new Uint8Array() }, phrases);
}

/** The user ID of the passkey in record, from one tap: Replace keeps it, so the new passkey has the same secret. */
export async function userIDOf(record: PasskeyRecord): Promise<Uint8Array<ArrayBuffer>> {
  return (await tap(fromBase64(record.credential))).userID;
}

/** Asks the passkey for its secret and opens the Recovery Phrases in record, for identity on the drive whose Unlock Key is unlockKeyBytes. */
export async function openPhrase(crypto: ObsignetCrypto, record: PasskeyRecord, identity: string, unlockKeyBytes: Uint8Array<ArrayBuffer>): Promise<string> {
  const credential = fromBase64(record.credential);
  const tapped = await tapFor(record);
  return crypto.passkeyOpen(tapped.userID, tapped.prf, boundTo(credential, identity, await sha256(unlockKeyBytes)), fromBase64(record.sealed));
}

/** Seals record's passkey again over phrase A, which it opens, and the new phrase B (#265): one tap. */
export async function addPhraseB(session: Session, record: PasskeyRecord, phraseB: string): Promise<void> {
  const credential = fromBase64(record.credential);
  const tapped = await tapFor(record);
  const bound = boundTo(credential, session.identity, await sha256(await unlockKey()));
  const phraseA = await session.crypto.passkeyOpen(tapped.userID, tapped.prf, bound, fromBase64(record.sealed));
  await save(session, { ...record }, tapped, phraseA + "\n" + phraseB);
}

/** The tap that opens record: with its PRF salt if it uses one, which must then be given. */
async function tapFor(record: PasskeyRecord): Promise<Tapped> {
  if (record.v !== RECORD_VERSION) throw new OldRecordError();
  const prf = record.secret === "prf";
  const tapped = await tap(fromBase64(record.credential), prf ? fromBase64(record.salt!) : undefined);
  if (prf && !tapped.prf.length) throw new Error("The passkey didn't give its secret this time. Try again, or use your Recovery Phrase.");
  return tapped;
}

async function save(session: Session, record: PasskeyRecord, tapped: Tapped, phrases: string) {
  const credential = fromBase64(record.credential);
  const bound = boundTo(credential, session.identity, await sha256(await unlockKey()));
  record.sealed = base64(await session.crypto.passkeySeal(tapped.userID, tapped.prf, bound, phrases));
  await saveUnlockPasskey(session, { ...record, phrase: phrases });
}

/** What a record is bound to: its credential ID, the identity and the drive's Unlock Key hash, each length-prefixed. */
export function boundTo(credential: Uint8Array, identity: string, drive: Uint8Array): Uint8Array<ArrayBuffer> {
  return concat(BOUND_LABEL, ...[credential, new TextEncoder().encode(identity), drive].flatMap((part) => [new Uint8Array([part.length >> 8, part.length & 0xff]), part]));
}

/** One passkey tap: its user ID, and the PRF secret for salt if one is asked for and given (empty if not). */
async function tap(credential: Uint8Array<ArrayBuffer>, salt?: Uint8Array<ArrayBuffer>): Promise<Tapped> {
  const assertion = (await navigator.credentials.get({
    publicKey: {
      challenge: random(32), // nothing checks the signature; the passkey's secret is what opens the record
      rpId: location.hostname,
      allowCredentials: [{ type: "public-key", id: credential }],
      userVerification: "required",
      ...(salt && { extensions: { prf: { eval: { first: salt } } } }),
    },
  })) as PublicKeyCredential | null;
  const handle = (assertion?.response as AuthenticatorAssertionResponse | undefined)?.userHandle;
  if (!handle || handle.byteLength !== USER_ID_SIZE) throw new NoUserIDError();
  const first = salt && assertion!.getClientExtensionResults().prf?.results?.first;
  return { userID: new Uint8Array(handle), prf: first ? bytesOf(first) : new Uint8Array() };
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
