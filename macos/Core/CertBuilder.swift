import Foundation

/// Builds a writ certificate exactly as internal/grantcert (Go) and the
/// Android app's CertBuilder do, so the server and the outposts accept it.
/// internal/grantcert/testdata/vectors.json holds all three to it: change one
/// and you change the others.
enum CertBuilder {
    static let principal = "agent"
    static let machinesOption = "machines@writ"
    static let allMachines = "*"
    static let backdate: TimeInterval = 5 * 60
    static let signatureFormat = "rsa-sha2-512"

    private static let certTypes = [
        "ssh-rsa": "ssh-rsa-cert-v01@openssh.com",
        "ecdsa-sha2-nistp384": "ecdsa-sha2-nistp384-cert-v01@openssh.com",
        "ecdsa-sha2-nistp521": "ecdsa-sha2-nistp521-cert-v01@openssh.com",
    ]

    struct Terms {
        var grantID: String
        var serial: UInt64
        var machines: [String]
        var validAfter: UInt64 // unix seconds
        var validBefore: UInt64
    }

    /// The part of a certificate that gets signed.
    struct Unsigned {
        let certType: String
        let grantID: String
        let tbs: Data

        /// Appends the raw PKCS#1 v1.5 SHA-512 signature and returns the
        /// authorized_keys line.
        func finish(signature: Data) -> String {
            let sig = SSHWriter.build {
                $0.string(signatureFormat)
                $0.string(signature)
            }
            let cert = SSHWriter.build {
                $0.raw(tbs)
                $0.string(sig)
            }
            return "\(certType) \(cert.base64EncodedString()) writ:\(grantID)"
        }
    }

    /// Sorts and dedupes machines; "*" must stand alone.
    static func normalize(_ machines: [String]) throws -> [String] {
        guard !machines.isEmpty else { throw WritError("Choose at least one machine") }
        if machines.contains(allMachines) {
            guard machines.count == 1 else { throw WritError("\"*\" must be the only machine") }
            return machines
        }
        // By bytes, as Go sorts. (Names are lowercase ASCII, digits and dashes.)
        return Set(machines).sorted { $0.utf8.lexicographicallyPrecedes($1.utf8) }
    }

    static func build(agentKey: SSHPublicKey, caKey: SSHPublicKey, terms: Terms, nonce: Data? = nil) throws -> Unsigned {
        guard let certType = certTypes[agentKey.type] else {
            throw WritError("The agent's key type, \(agentKey.type), isn't supported")
        }
        let machines = try normalize(terms.machines).joined(separator: ",")
        var key = SSHReader(agentKey.blob)
        _ = try key.string() // the type; the certificate has its own
        let nonce = nonce ?? Data((0..<32).map { _ in UInt8.random(in: .min ... .max) }) // SystemRandomNumberGenerator
        let tbs = SSHWriter.build { w in
            w.string(certType)
            w.string(nonce)
            w.raw(key.rest)
            w.u64(terms.serial)
            w.u32(1) // user certificate
            w.string(terms.grantID)
            w.string(SSHWriter.build { $0.string(principal) })
            w.u64(terms.validAfter)
            w.u64(terms.validBefore)
            // Critical options: name, then the value wrapped in its own string.
            w.string(SSHWriter.build {
                $0.string(machinesOption)
                $0.string(SSHWriter.build { $0.string(machines) })
            })
            w.string(Data()) // extensions: none
            w.string(Data()) // reserved
            w.string(caKey.blob)
        }
        return Unsigned(certType: certType, grantID: terms.grantID, tbs: tbs)
    }
}
