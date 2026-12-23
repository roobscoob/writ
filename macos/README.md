# Writ for Mac

The approver as a menu bar app. A request comes up on screen, saying what's
asked and why, with Touch ID already listening: one touch signs the certificate
with this Mac's own CA key. Not Now puts it off to the menu, which also lists
who has access, to revoke it. To install it, see `deploy/README.md`.

```sh
nix build .#mac    # on a Mac with Xcode 26+; runs the tests
```

- `Core/`: the certificate (`CertBuilder`, which must build exactly what
  `internal/grantcert` does), the key, and the approver API.
- `App/`: the request popup, the menu and notifications.
- `Helper/`: the root daemon that keeps the key and the server token.
- `Tests/`: run by the build, against the vectors Go and Android share.

## The key

Every agent's OpenSSH has to be able to read the CA key in its certificate,
which today means RSA. The Secure Enclave has no RSA, and its ML-DSA-65/87 keys
aren't in OpenSSH 10.6. So the CA key is RSA-4096, encrypted to an ML-KEM-1024
key that is in the Secure Enclave. Each use of that needs a fingerprint that was
enrolled when it was made: there's no password fallback, and changing the Mac's
fingerprints ends it (Reset This Mac makes a new one). The RSA key is in the
app's memory only while it signs.

Anything the app could read as you, any program running as you could too, and a
keychain group of the app's own takes a paid Apple Developer membership. So a
root helper keeps the encrypted key and the server token in
`/Library/Application Support/writ-approver`, and XPC lets only the exact build
of the app it was built with (by cdhash) talk to it. The app has the hardened
runtime, so other programs can't debug it or load code into it.

This doesn't protect against root on the Mac, which could replace the app and
wait for a fingerprint. Every session still needs a grant on the server, where
it's recorded.

## Hearing of requests

There's no push service: the app keeps a request to the server open, which
answers when a grant changes, and starts over when the Mac wakes. It has to be
able to reach the server, so it needs the tailnet.
