# Independent implementation of the Keepsafe sealed-object format v2, suites
# 1 and 2, written from the description in ../doc.go and #250 using
# pyca/cryptography, libsodium, hashlib and pycryptodome instead of Go's
# crypto packages. It must print the same digests that TestFormatIsFrozen
# pins; if the two ever disagree, one of them is wrong.
#
#   python3 -m venv .venv && .venv/bin/pip install cryptography pynacl pycryptodome
#   .venv/bin/python internal/seal/testdata/format_v2.py
import hashlib, hmac, struct
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from nacl.bindings import crypto_aead_xchacha20poly1305_ietf_encrypt as xchacha
from Crypto.Hash import cSHAKE256

SEG = 64 * 1024

def hkdf(key, salt, label):
    return HKDF(hashes.SHA256(), 32, salt, label.encode()).derive(key)

def hkdf_sha3(key, salt, label):
    return HKDF(hashes.SHA3_512(), 64, salt, label.encode()).derive(key)

def context(purpose, *ids):
    out = b""
    for part in (purpose.encode(),) + ids:
        out += struct.pack(">I", len(part)) + part
    return out

# Format 2 takes one key per layer, each from its own root (#246).
def seal(aes_key, xchacha_key, epoch, ctx, salt, plaintext):
    header = bytes([2, 1]) + struct.pack(">I", epoch) + salt
    aes = AESGCM(hkdf(aes_key, salt, "keepsafe/v2/layer/aes-256-gcm"))
    xkey = hkdf(xchacha_key, salt, "keepsafe/v2/layer/xchacha20-poly1305")
    segments = [plaintext[i:i + SEG] for i in range(0, len(plaintext), SEG)] or [b""]
    out = header
    for n, seg in enumerate(segments):
        ad = header + bytes([1 if n == len(segments) - 1 else 0]) + ctx
        inner = aes.encrypt(b"\0" * 4 + struct.pack(">Q", n), seg, ad)
        out += xchacha(inner, ad, b"\0" * 16 + struct.pack(">Q", n), xkey)
    return out

aes_key, xchacha_key = bytes([0x42]) * 32, bytes([0x24]) * 32
ctx = context("chunk", b"version-1", bytes([0, 0, 0, 3]))
plaintext = bytes((i * 7) & 0xFF for i in range(SEG + 10))
print(hashlib.sha256(seal(aes_key, xchacha_key, 7, ctx, bytes([0x5A]) * 16, plaintext)).hexdigest())

# Suite 2 (#250) adds a Keccak layer with its own 512-bit key, from a third
# root. Inside to outside: Keccak, XChaCha20-Poly1305, AES-256-GCM.
STREAM, MAC = "keepsafe/v2/layer/keccak-stream", "keepsafe/v2/layer/keccak-mac"

def keccak_layer(stream_key, mac_key, n, ad, seg):
    number = struct.pack(">Q", n)
    keystream = cSHAKE256.new(data=stream_key + number, custom=STREAM.encode()).read(len(seg))
    ct = bytes(a ^ b for a, b in zip(seg, keystream))
    tag = hmac.new(mac_key, number + struct.pack(">Q", len(ad)) + ad + ct, hashlib.sha3_512).digest()
    return ct + tag

def seal_suite2(aes_key, xchacha_key, keccak_key, epoch, ctx, salt, plaintext):
    header = bytes([2, 2]) + struct.pack(">I", epoch) + salt
    aes = AESGCM(hkdf(aes_key, salt, "keepsafe/v2/layer/aes-256-gcm"))
    xkey = hkdf(xchacha_key, salt, "keepsafe/v2/layer/xchacha20-poly1305")
    stream_key, mac_key = hkdf_sha3(keccak_key, salt, STREAM), hkdf_sha3(keccak_key, salt, MAC)
    segments = [plaintext[i:i + SEG] for i in range(0, len(plaintext), SEG)] or [b""]
    out = header
    for n, seg in enumerate(segments):
        ad = header + bytes([1 if n == len(segments) - 1 else 0]) + ctx
        inner = keccak_layer(stream_key, mac_key, n, ad, seg)
        middle = xchacha(inner, ad, b"\0" * 16 + struct.pack(">Q", n), xkey)
        out += aes.encrypt(b"\0" * 4 + struct.pack(">Q", n), middle, ad)
    return out

keccak_key = bytes([0x66]) * 64
print(hashlib.sha256(seal_suite2(aes_key, xchacha_key, keccak_key, 7, ctx, bytes([0x5A]) * 16, plaintext)).hexdigest())
