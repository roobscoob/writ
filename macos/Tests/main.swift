// Run by the Nix build: does the Mac app build the certificates Go and the
// Android app do? Usage: tests VECTORS.json
import Foundation

struct Vector: Decodable {
    var name, agentKey, caKey, grantId, certificate: String
    var serial, validAfter, validBefore: UInt64
    var machines: [String]
    var nonce, tbs, signature: Data
}

var failures = 0
func check(_ ok: Bool, _ what: String) {
    print(ok ? "ok    \(what)" : "FAIL  \(what)")
    if !ok { failures += 1 }
}

let decoder = JSONDecoder()
decoder.keyDecodingStrategy = .convertFromSnakeCase
let vectors = try decoder.decode([Vector].self, from: Data(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1])))
check(!vectors.isEmpty, "there are vectors")
for v in vectors {
    let unsigned = try CertBuilder.build(
        agentKey: SSHPublicKey(line: v.agentKey), caKey: SSHPublicKey(line: v.caKey),
        terms: .init(grantID: v.grantId, serial: v.serial, machines: v.machines, validAfter: v.validAfter, validBefore: v.validBefore),
        nonce: v.nonce)
    check(unsigned.tbs == v.tbs, "\(v.name): signed part")
    check(unsigned.finish(signature: v.signature) == v.certificate, "\(v.name): certificate")
}
check((try? CertBuilder.normalize(["*", "kokuzo"])) == nil, "\"*\" with others is refused")
check((try? CertBuilder.normalize([])) == nil, "no machines is refused")

// A key as Security.framework exports it, in OpenSSH's form: sign with one,
// check with the other.
var error: Unmanaged<CFError>?
let rsa = SecKeyCreateRandomKey([kSecAttrKeyType: kSecAttrKeyTypeRSA, kSecAttrKeySizeInBits: 4096] as CFDictionary, &error)!
let der = SecKeyCopyExternalRepresentation(SecKeyCopyPublicKey(rsa)!, &error)! as Data
let ssh = try SSHPublicKey(pkcs1: der)
var fields = SSHReader(ssh.blob)
check(try fields.string() == Data("ssh-rsa".utf8), "RSA key: type")
check(try fields.string() == Data([1, 0, 1]), "RSA key: exponent")
check(try fields.string().count == 513, "RSA key: 4096-bit modulus") // with its leading zero
check(try SSHPublicKey(line: ssh.authorizedKey + " comment") == ssh, "RSA key: round trip")

// Times as Go writes them, and the approval rules.
let grant = try API.decoder.decode(Grant.self, from: Data("""
    {"id":"abcdefghij23","serial":4,"agent":"claude","state":"pending","name":"n","reason":"r",
     "public_key":"\(vectors[0].agentKey)","requested_machines":["kokuzo"],
     "requested_expires_at":"2026-12-23T23:00:00+09:00","created_at":"2026-12-23T13:00:00.5Z"}
    """.utf8))
let requested = Date(timeIntervalSince1970: 1798034400)
check(grant.requestedExpiresAt == requested, "time with an offset")
check(Approval.defaultLease(grant, now: requested.addingTimeInterval(-3600)) == requested, "default lease: as requested")
check(Approval.defaultLease(grant, now: requested) == requested.addingTimeInterval(3600), "default lease: an hour once that's past")
let now = requested.addingTimeInterval(-3600.4)
let (_, lease) = try Approval.certificate(for: grant, machines: ["kokuzo"], until: .distantFuture, caKey: ssh, now: now)
check(lease == requested.addingTimeInterval(-3601 + Approval.extensionCeiling), "the lease stops at the ceiling")
check((try? Approval.certificate(for: grant, machines: ["kokuzo"], until: now, caKey: ssh, now: now)) == nil, "an end in the past is refused")

// The popup's requests: one after another, and decided here or elsewhere.
func request(_ id: String, _ serial: UInt64) -> Grant {
    var g = grant
    g.id = id
    g.serial = serial
    return g
}
let (a, b, c) = (request("a", 1), request("b", 2), request("c", 3))
do {
    var q = RequestQueue()
    check(q.sync([]) == .none && q.current == nil, "queue: nothing pending, nothing shown")
    check(q.sync([a]) == .started && q.current?.grant == a && q.current?.phase == .ready, "queue: a request comes up")
    q.set(.working, for: "a")
    q.set(.done(approved: true, "Approved"), for: "a")
    check(q.sync([]) == .none && q.current?.phase.isDone == true, "queue: its outcome stays up when it leaves the list")
    check(q.leave("a") && q.current == nil, "queue: then it goes")
    check(q.sync([a]) == .none, "queue: a list from before it was decided doesn't bring it back")
    check(q.sync([b]) == .started && q.current?.phase == .ready, "queue: the next request starts undecided, not as the last one ended")
    check(q.sync([]) == .endedElsewhere(b), "queue: and notices being decided elsewhere")
}
do {
    var q = RequestQueue()
    _ = q.sync([b, a, c])
    check(q.current?.grant == a && q.waiting == [b, c], "queue: several take turns, oldest first")
    q.set(.done(approved: false, "Denied"), for: "a")
    check(q.leave("a") && q.current?.grant == b && q.current?.phase == .ready, "queue: one waiting behind also starts undecided")
    q.set(.done(approved: true, "late"), for: "a")
    check(q.current?.phase == .ready, "queue: a late answer about the last one doesn't touch this one")
    check(!q.leave("a") && !q.leave("b") && q.current?.grant == b, "queue: only a finished request goes by itself")
    q.putOffCurrent()
    check(q.current?.grant == c && q.sync([b, c]) == .none && q.waiting.isEmpty, "queue: one put off doesn't come back by itself")
    q.show(b)
    check(q.current?.grant == b && q.waiting == [c] && q.current?.phase == .ready, "queue: but does from the menu, ahead of the one showing")
    q.set(.working, for: "b")
    check(q.sync([c]) == .none, "queue: one being decided here isn't taken for decided elsewhere")
}

print(failures == 0 ? "all passed" : "\(failures) failed")
exit(failures == 0 ? 0 : 1)
