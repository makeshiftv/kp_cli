Vendored from github.com/tobischo/gokeepasslib v3.7.1 (tests/examples removed).

Patches:
- Argon2id KDF support (header.go `KdfArgon2id`, credentials.go branch using `argon2.IDKey`).
  Upstream treats any non-Argon2d KDF UUID as AES-KDF, so Argon2id DBs fail with "HMAC mismatch".

Not patched here (handled in kp's save path, ../../kdbx.go):
- master seed / encryption IV / KDF salt are not regenerated on save.

Drop this fork once upstream ships Argon2id.
