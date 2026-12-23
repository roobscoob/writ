# writ

Short-lived, phone-approved, fully recorded SSH access for agents.

An agent asks for SSH access through an MCP tool, saying what it's for, why,
until when, and on which machines. You get a push notification, read the
request, and approve (possibly for less time or fewer machines) or deny it
with a reason the agent sees. Once approved, the agent SSHes in as the `agent`
user, and every command and its output is recorded where you can read it, live
or long after the access has expired.

Three pieces:

- **server** (`cmd/writ-server`): the MCP endpoint agents call, the API
  approvers use, and the record of every grant and session.
- **outpost** (`cmd/writ-outpost`): a small SSH server on every machine an agent can
  reach. It checks certificates, runs sessions as `agent`, and streams
  everything to the server.
- **Android app** (`android/`): push notifications, the approval screen, live and
  past sessions. It holds the CA key.
- **Mac app** (`macos/`): approve, deny and revoke from the menu bar, with
  Touch ID. It holds a CA key of its own.

`cmd/writ` is a command-line approver for trying things out: its CA key is a
plain file, so don't have real outposts trust it.

## How access works

Access is an OpenSSH user certificate over a keypair the agent generates
itself, so the private key never leaves the agent's machine or shows up in its
transcript.

**The server never holds a CA key.** An approver (the phone, the Mac, or `writ`) builds
the certificate from the grant and signs it with its own CA key; the server
only checks and records it. Outposts trust a pinned list of approver CA keys,
so a compromised server (it's the one piece agents talk to directly) can't
grant access, only refuse it.

A writ certificate (see `internal/grantcert`) has:

- principal `agent`, the only login anywhere;
- key ID = grant ID, serial = grant serial;
- critical option `machines@writ`: sorted machine names, or `*` for all
  (including machines enrolled later). Because it's critical, a stock sshd
  that somehow trusted the CA would refuse the certificate rather than ignore
  the restriction;
- no extensions: no PTY, no port or agent forwarding, no user rc;
- valid from 5 minutes before approval (for clock skew) to the expiry.

**Key policy** (`grantcert.CheckKey`), for agent keys and CA keys alike: RSA
of 3072+ bits, ECDSA P-384/P-521, or ML-DSA. Ed25519 and P-256 are refused, as
the December 2026 NSA advisory doesn't approve them. RSA CAs sign with
`rsa-sha2-512`. ML-DSA CA keys would break agents on OpenSSH before 10.6, so
CAs are RSA-4096 for now.

## MCP tools

- `list_machines`
- `request_ssh_access(name, reason, public_key, machines, expires_at | duration, wait_seconds?)`:
  waits up to `wait_seconds` (default 50) for a decision, sending progress
  notifications while it waits, then reports `pending` with the grant ID.
- `check_ssh_request(id, wait_seconds?)`: keep waiting, or read the outcome.
- `extend_ssh_access(id, expires_at | duration, reason)`: move the end of an
  active grant, with no approval needed, up to the certificate's own expiry. The
  apps sign certificates for 7 days and send the lease the approver chose,
  so an agent can extend up to 7 days; the approver gets a push each time and
  can revoke. Outposts and the relay enforce the lease through the server.
  Once approved it returns the certificate, known_hosts lines and the ssh
  command per machine.

An agent may have at most 3 undecided requests and ask for at most 7 days
(`-max-duration`). Approvers can sign up to 30 days.

## History API

Every request and session, by every agent, with full transcripts. It's on both
the tailnet and the public endpoint, for agents: authenticate with an agent
token, or with a read-only ticket that lasts an hour, from the MCP tool
`get_history_access`. An agent in a sandbox (claude.ai) never sees its
connector's token, but can curl with a ticket.

```
GET /api/history/sessions?machine=&agent=&before=&limit=   newest first
GET /api/history/sessions/{id}[?format=text]               events (text, or base64 if binary), or a plain transcript
GET /api/history/grants?machine=&agent=&before=&limit=      requests: reasons, decisions
GET /api/history/grants/{id}                                one request and its sessions
```

Lists return `next_before` when there's more; pass it as `before`.

## Approver API

Bearer token from pairing. JSON shapes are in `internal/api`.

```
POST /api/pair                  {code, ca_key, push_token?} -> {token, approver}   (no auth)
GET  /api/grants[?state=all]    pending + active, or everything
                                (with If-None-Match: <ETag> and ?wait=N, up to
                                60, waits for a change; 304 if there's none)
GET  /api/grants/{id}
POST /api/grants/{id}/approve   {certificate}
POST /api/grants/{id}/deny      {reason}
POST /api/grants/{id}/revoke    {reason}
GET  /api/machines
PUT  /api/push-token            {token}
```

When one approver approves, denies or revokes, the others get a
`grant_decided` push, so they stop asking and you see it everywhere.

A name can be paired again once its approver is revoked; the old one is kept,
renamed, for the grants it decided.

`internal/grantcert/testdata/vectors.json` holds certificates that the Go,
Android and Mac code must all build byte for byte. A change to the format needs
`go test ./internal/grantcert -run TestVectors -update` and all three changed.

## Running it

```sh
direnv allow                       # or: nix develop
just test

export WRIT_DB=writ.db
go run ./cmd/writ-server machine add -host-key "ssh-rsa AAAA..." kokuzo kokuzo.tailc38f.ts.net
go run ./cmd/writ-server agent add -url http://127.0.0.1:8080 claude   # prints the `claude mcp add` line
go run ./cmd/writ-server approver pair laptop                         # prints a pairing code
go run ./cmd/writ-server serve

go run ./cmd/writ pair http://127.0.0.1:8080 ABCD-EFGH   # makes an RSA-4096 CA key on first use
go run ./cmd/writ ls
go run ./cmd/writ show <id>
go run ./cmd/writ approve [-for 1h] [-machines kokuzo] <id>
go run ./cmd/writ deny <id> only the journal, not a shell
```

## Agents off the tailnet (claude.ai)

A cloud sandbox like claude.ai's has a shell but no route to the tailnet:
just HTTPS, through a proxy, to domains you allow. So writ-server has a second,
public listener (`-public-listen`, `-public-url`; in the image 0.0.0.0:8081 and
https://writ-mcp.hall.ly, behind a Cloudflare tunnel) serving only:

- `/mcp`, the same MCP endpoint;
- `/ssh/{machine}`: a WebSocket relay to that machine's outpost. It opens
  only with a relay ticket (`Authorization: Bearer writ_relay_<grant>_<hmac>`,
  an HMAC of the grant ID under a key kept in the database) for an active
  grant covering the machine. It closes as soon as the grant is revoked or
  expires. It carries SSH, so it sees only ciphertext: the outpost still checks
  the phone-signed certificate and records everything. Outposts report the
  address to dial in their hello (`listen`), since the server can't resolve
  tailnet names;
- `/dl/writ-proxy.py`: an ssh ProxyCommand (Python, standard library only)
  that speaks that WebSocket over HTTPS, through `HTTPS_PROXY` with CONNECT,
  trusting `SSL_CERT_FILE` for an intercepting proxy;
- `/dl/ssh`, `/dl/ssh-keygen`: static OpenSSH 10.6 (x86_64 Linux, musl) for
  sandboxes whose ssh is missing or predates ML-KEM (9.9).

The approver and outpost APIs stay on the tailnet listener. When a grant is
approved, the agent gets the ticket and the exact commands, e.g.:

```sh
export WRIT_RELAY_TICKET=writ_relay_...
ssh -i KEY -o IdentitiesOnly=yes -o HostKeyAlias=kokuzo -o UserKnownHostsFile=KEY-known_hosts-relay \
  -o StrictHostKeyChecking=yes -o ProxyCommand="python3 /tmp/writ/writ-proxy.py kokuzo" agent@kokuzo 'uptime'
```

The sandbox needs writ-mcp.hall.ly on its list of allowed domains.

## Outpost

`cmd/writ-outpost` (`internal/outpost`) is an SSH server on port 2222:

- It accepts only `agent` logins with a writ certificate that's current, covers
  this machine and is signed by a CA pinned in its config.
- Key exchange is hybrid ML-KEM only (`mlkem768x25519-sha256`), ciphers are
  256-bit, and the host key is RSA-4096 signing with SHA-512.
- Each exec request becomes a session on the server, which checks again that
  the grant is active and the certificate is exactly the approved one. Stdin,
  stdout and stderr are recorded before they're passed on, and streamed to the
  server live.
- If the server says the grant was revoked or expired, or it can't be reached
  for 30 seconds, the command is killed. Its process tree goes too: a process
  group on Linux, a job object on Windows. The connection closes when the
  certificate expires.
- No PTY, shell, sftp/scp, or forwarding of any kind.
- On Linux it runs as root and runs commands as `agent`. On Windows it runs as a
  SYSTEM service and logs `agent` on with a password only it can read, running
  commands in Windows PowerShell.

Deploying: see `deploy/README.md`.

## Next

- kokuzo's outpost into nixos-config (`nixosModules.outpost`,
  eepy-engineering/nixos-config#2); until then it's a transient unit that a
  reboot undoes.
- Spool events to disk when the server is unreachable, rather than killing
  the session after 30 seconds.
