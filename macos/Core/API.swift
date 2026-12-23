import Foundation

// The approver API's JSON, as in internal/api/api.go.

struct Grant: Codable, Identifiable, Equatable {
    var id: String
    var serial: UInt64
    var agent: String
    var state: String
    var name: String
    var reason: String
    var publicKey: String
    var publicKeyFingerprint: String?
    var requestedMachines: [String]
    var requestedExpiresAt: Date
    var createdAt: Date
    var approver: String?
    var denyReason: String?
    var machines: [String]?
    var expiresAt: Date?
    var extendableUntil: Date?
    var revokedBy: String?
    var revokeReason: String?

    var isPending: Bool { state == "pending" }
    var isActive: Bool { state == "active" }
}

struct Pairing: Codable, Equatable {
    var token: String
    var approver: String
}

struct API {
    var server: URL
    var token: String?

    /// No cache: the grants list is revalidated by hand (see `grants`).
    private static let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.urlCache = nil
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        c.timeoutIntervalForRequest = 80 // longer than the longest wait
        c.waitsForConnectivity = false
        return URLSession(configuration: c)
    }()

    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        d.dateDecodingStrategy = .custom { decoder in
            let s = try decoder.singleValueContainer().decode(String.self)
            for fraction in [false, true] {
                if let t = try? Date.ISO8601FormatStyle(includingFractionalSeconds: fraction).parse(s) { return t }
            }
            throw WritError("bad time \(s)")
        }
        return d
    }()

    private func request(_ method: String, _ path: String, body: [String: Any]? = nil) throws -> URLRequest {
        guard let url = URL(string: path, relativeTo: server) else { throw WritError("bad path") }
        var r = URLRequest(url: url)
        r.httpMethod = method
        if let token { r.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        if let body {
            r.setValue("application/json", forHTTPHeaderField: "Content-Type")
            r.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        return r
    }

    private func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        let (data, response) = try await Self.session.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw WritError("not an HTTP response") }
        guard http.statusCode < 400 else {
            struct Body: Decodable { var error: String }
            let message = (try? JSONDecoder().decode(Body.self, from: data))?.error
            throw APIError(status: http.statusCode, message: message ?? "the server answered \(http.statusCode)")
        }
        return (data, http)
    }

    func pair(code: String, caKey: String) async throws -> Pairing {
        let (data, _) = try await send(try request("POST", "/api/pair", body: ["code": code, "ca_key": caKey]))
        return try Self.decoder.decode(Pairing.self, from: data)
    }

    /// The pending and active grants, and a tag for them. Given the last tag,
    /// waits up to a minute for the list to change and returns nil if it
    /// hasn't. A server from before tags answers at once, with none.
    func grants(since tag: String?) async throws -> (grants: [Grant], tag: String?)? {
        var r = try request("GET", tag == nil ? "/api/grants" : "/api/grants?wait=55")
        if let tag { r.setValue(tag, forHTTPHeaderField: "If-None-Match") }
        let (data, http) = try await send(r)
        if http.statusCode == 304 { return nil }
        return (try Self.decoder.decode([Grant].self, from: data), http.value(forHTTPHeaderField: "ETag"))
    }

    func grant(_ id: String) async throws -> Grant {
        try Self.decoder.decode(Grant.self, from: try await send(try request("GET", "/api/grants/\(id)")).0)
    }

    func approve(_ id: String, certificate: String, leaseUntil: Date) async throws -> Grant {
        try await decide(id, "approve", ["certificate": certificate, "lease_until": leaseUntil.formatted(.iso8601)])
    }

    func deny(_ id: String, reason: String) async throws -> Grant { try await decide(id, "deny", ["reason": reason]) }

    func revoke(_ id: String, reason: String) async throws -> Grant { try await decide(id, "revoke", ["reason": reason]) }

    private func decide(_ id: String, _ verb: String, _ body: [String: Any]) async throws -> Grant {
        try Self.decoder.decode(Grant.self, from: try await send(try request("POST", "/api/grants/\(id)/\(verb)", body: body)).0)
    }
}

struct APIError: LocalizedError {
    var status: Int
    var message: String
    var errorDescription: String? { message.prefix(1).uppercased() + message.dropFirst() }
}
