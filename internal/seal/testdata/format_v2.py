# Independent implementation of the Keepsafe sealed-object format v2, written
# from the description in ../doc.go using pyca/cryptography and libsodium
# instead of Go's crypto packages. It must print the same digest that
# TestFormatIsFrozen pins; if the two ever disagree, one of them is wrong.
#
#   python3 -m venv .venv && .venv/bin/pip install cryptography pynacl
#   .venv/bin/python internal/seal/testdata/format_v2.py
import hashlib, struct
from cryptography.hazmat.primitives.kdf.hkdf import HKDF
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from nacl.bindings import crypto_aead_xchacha20poly1305_ietf_encrypt as xchacha

SEG = 64 * 1024

def hkdf(key, salt, label):
    return HKDF(hashes.SHA256(), 32, salt, label.encode()).derive(key)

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
