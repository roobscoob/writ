import Foundation

/// Writes the SSH wire encoding (RFC 4251 §5).
struct SSHWriter {
    private(set) var data = Data()

    mutating func u32(_ v: UInt32) { withUnsafeBytes(of: v.bigEndian) { data.append(contentsOf: $0) } }
    mutating func u64(_ v: UInt64) { withUnsafeBytes(of: v.bigEndian) { data.append(contentsOf: $0) } }
    mutating func raw(_ d: Data) { data.append(d) }

    mutating func string(_ d: Data) {
        u32(UInt32(d.count))
        data.append(d)
    }

    mutating func string(_ s: String) { string(Data(s.utf8)) }

    /// A non-negative integer, given as big-endian bytes.
    mutating func mpint(_ bytes: Data) {
        var b = Data(bytes.drop { $0 == 0 })
        if let first = b.first, first & 0x80 != 0 { b.insert(0, at: b.startIndex) }
        string(b)
    }

    static func build(_ body: (inout SSHWriter) -> Void) -> Data {
        var w = SSHWriter()
        body(&w)
        return w.data
    }
}

/// Reads the SSH wire encoding.
struct SSHReader {
    private(set) var rest: Data

    init(_ data: Data) { rest = data }

    mutating func string() throws -> Data {
        guard rest.count >= 4 else { throw WritError("truncated key") }
        let n = rest.prefix(4).reduce(0) { $0 << 8 | Int($1) }
        rest = rest.dropFirst(4)
        guard rest.count >= n else { throw WritError("truncated key") }
        defer { rest = rest.dropFirst(n) }
        return Data(rest.prefix(n))
    }
}

/// An OpenSSH public key: its algorithm name and wire blob.
struct SSHPublicKey: Equatable {
    let type: String
    let blob: Data

    /// The authorized_keys form, without a comment.
    var authorizedKey: String { "\(type) \(blob.base64EncodedString())" }

    init(type: String, blob: Data) {
        self.type = type
        self.blob = blob
    }

    /// Parses "type base64 [comment]".
    init(line: String) throws {
        let parts = line.split(whereSeparator: \.isWhitespace)
        guard parts.count >= 2, let blob = Data(base64Encoded: String(parts[1])) else {
            throw WritError("not an OpenSSH public key")
        }
        var r = SSHReader(blob)
        let type = String(decoding: try r.string(), as: UTF8.self)
        guard type == parts[0] else { throw WritError("key type \(type) doesn't match \(parts[0])") }
        self.init(type: type, blob: blob)
    }

    /// Converts a PKCS#1 RSAPublicKey (what Security.framework exports).
    init(pkcs1 der: Data) throws {
        var d = DERReader(der)
        var seq = DERReader(try d.element(tag: 0x30))
        let n = try seq.element(tag: 0x02)
        let e = try seq.element(tag: 0x02)
        self.init(type: "ssh-rsa", blob: SSHWriter.build {
            $0.string("ssh-rsa")
            $0.mpint(e)
            $0.mpint(n)
        })
    }
}

/// Just enough DER to read an RSA public key.
private struct DERReader {
    private var rest: Data

    init(_ data: Data) { rest = data }

    mutating func element(tag: UInt8) throws -> Data {
        guard rest.popFirst() == tag, let first = rest.popFirst() else { throw WritError("malformed RSA key") }
        var length = Int(first)
        if first & 0x80 != 0 {
            let count = Int(first & 0x7f)
            guard (1...4).contains(count), rest.count >= count else { throw WritError("malformed RSA key") }
            length = rest.prefix(count).reduce(0) { $0 << 8 | Int($1) }
            rest = rest.dropFirst(count)
        }
        guard rest.count >= length else { throw WritError("malformed RSA key") }
        defer { rest = rest.dropFirst(length) }
        return Data(rest.prefix(length))
    }
}

struct WritError: LocalizedError {
    let errorDescription: String?
    init(_ message: String) { errorDescription = message }
}
