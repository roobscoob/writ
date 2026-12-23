import AppKit
import SwiftUI

/// What the helper keeps for this user.
struct ApproverState: Codable, Equatable {
    var caKey: SealedCAKey
    var server: URL?
    var pairing: Pairing?
}

/// The root helper's client.
enum HelperClient {
    static func load() async throws -> ApproverState? {
        let data: Data? = try await call { helper, done in
            helper.load { data, error in done(error.map { .failure(WritError($0)) } ?? .success(data)) }
        }
        return try data.map { try JSONDecoder().decode(ApproverState.self, from: $0) }
    }

    static func save(_ state: ApproverState?) async throws {
        let data = try state.map { try JSONEncoder().encode($0) }
        let _: Void = try await call { helper, done in
            helper.save(data) { error in done(error.map { .failure(WritError($0)) } ?? .success(())) }
        }
    }

    private static func call<T>(_ body: @escaping (HelperProtocol, @escaping (Result<T, Error>) -> Void) -> Void) async throws -> T {
        let connection = NSXPCConnection(machServiceName: helperServiceName, options: .privileged)
        connection.remoteObjectInterface = NSXPCInterface(with: HelperProtocol.self)
        connection.resume()
        defer { connection.invalidate() }
        return try await withCheckedThrowingContinuation { continuation in
            // Either this handler or the reply is called, once.
            let proxy = connection.remoteObjectProxyWithErrorHandler { continuation.resume(throwing: $0) }
            body(proxy as! HelperProtocol) { continuation.resume(with: $0) }
        }
    }
}

@MainActor
final class Model: ObservableObject {
    static let shared = Model()

    enum Phase: Equatable {
        case starting(String)
        case broken(String)
        case unpaired
        case paired
    }

    @Published private(set) var phase = Phase.starting("Starting…")
    @Published private(set) var state: ApproverState?
    /// Pending and active grants, newest first.
    @Published private(set) var grants: [Grant] = []
    /// Why the list may be out of date.
    @Published private(set) var offline: String?
    /// The latest of every grant with a window open, decided or not.
    @Published private(set) var details: [String: Grant] = [:]
    /// Grants being decided right now.
    @Published private(set) var busy: Set<String> = []

    private var polling: Task<Void, Never>?
    private var windows: [String: NSWindow] = [:]

    var pending: [Grant] { grants.filter(\.isPending) }
    var active: [Grant] { grants.filter(\.isActive) }

    private var api: API? {
        guard let server = state?.server, let token = state?.pairing?.token else { return nil }
        return API(server: server, token: token)
    }

    // MARK: Setting up

    func start() async {
        phase = .starting("Starting…")
        do {
            if let saved = try await HelperClient.load() {
                state = saved
            } else {
                phase = .starting("Making this Mac's signing key…")
                let key = try await Task.detached(priority: .userInitiated) { try SealedCAKey.create() }.value
                let fresh = ApproverState(caKey: key)
                try await HelperClient.save(fresh)
                state = fresh
            }
            phase = state?.pairing == nil ? .unpaired : .paired
            poll()
        } catch {
            phase = .broken(error.localizedDescription)
        }
    }

    func pair(server: String, code: String) async throws {
        guard var next = state else { return }
        let trimmed = server.trimmingCharacters(in: .whitespaces)
        guard let url = URL(string: trimmed.hasSuffix("/") ? String(trimmed.dropLast()) : trimmed),
              ["https", "http"].contains(url.scheme), url.host != nil
        else { throw WritError("The server must be an https:// address") }
        next.pairing = try await API(server: url).pair(
            code: code.trimmingCharacters(in: .whitespaces), caKey: next.caKey.publicKey)
        next.server = url
        try await HelperClient.save(next)
        state = next
        phase = .paired
        poll()
    }

    /// Deletes the key and the pairing, and makes a new key.
    func reset() async {
        polling?.cancel()
        grants = []
        do {
            try await HelperClient.save(nil)
            state = nil
        } catch {
            phase = .broken(error.localizedDescription)
            return
        }
        await start()
    }

    // MARK: Listening

    /// Keeps the list current, with a request that the server holds open until
    /// something changes. Starts over if it's already running.
    func poll() {
        polling?.cancel()
        guard let api else { return }
        polling = Task { [weak self] in
            var tag: String?
            var failures = 0
            while !Task.isCancelled {
                do {
                    if let (grants, next) = try await api.grants(since: tag) {
                        guard !Task.isCancelled else { return }
                        self?.update(grants)
                        tag = next
                    }
                    self?.offline = nil
                    failures = 0
                    // A server without tags can't hold the request open.
                    if tag == nil { try await Task.sleep(for: .seconds(5)) }
                } catch {
                    guard !Task.isCancelled else { return }
                    tag = nil
                    failures += 1
                    self?.offline = (error as? APIError)?.status == 401
                        ? "The server no longer accepts this Mac. Set it up again."
                        : "Can’t reach the server: \(error.localizedDescription)"
                    try? await Task.sleep(for: .seconds(min(30, 1 << min(failures, 5))))
                }
            }
        }
    }

    private func update(_ latest: [Grant]) {
        let old = Dictionary(uniqueKeysWithValues: grants.map { ($0.id, $0) })
        grants = latest
        for g in latest {
            if details[g.id] != nil { details[g.id] = g }
            let was = old[g.id]
            if g.isPending, was == nil {
                Notifications.shared.request(g)
            } else if g.isActive, let was, was.isActive, let from = was.expiresAt, let to = g.expiresAt, to > from {
                Notifications.shared.extended(g)
            }
        }
        // Whatever is no longer waiting: stop asking, and learn how it went if
        // it's on screen.
        let ids = Set(latest.map(\.id))
        for g in old.values where g.isPending {
            if latest.contains(where: { $0.id == g.id && $0.isPending }) { continue }
            Notifications.shared.withdraw(g.id)
        }
        for id in details.keys where !ids.contains(id) { refresh(id) }
    }

    private func refresh(_ id: String) {
        guard let api else { return }
        Task {
            if let g = try? await api.grant(id), details[id] != nil { details[id] = g }
        }
    }

    // MARK: Deciding

    /// Asks for a fingerprint, signs the certificate and sends it. Returns
    /// false if the person dismissed the prompt.
    func approve(_ g: Grant, machines: [String], until: Date) async throws -> Bool {
        guard let api, let key = state?.caKey, !busy.contains(g.id) else { return false }
        busy.insert(g.id)
        defer { busy.remove(g.id) }
        let machines = try CertBuilder.normalize(machines)
        let (unsigned, lease) = try Approval.certificate(
            for: g, machines: machines, until: until, caKey: SSHPublicKey(line: key.publicKey))
        // macOS puts "Writ is trying to" in front.
        let reason = "approve \(g.agent)’s access to \(machinesLabel(machines)) until \(lease.short)"
        let signature: Data
        do {
            signature = try await Task.detached(priority: .userInitiated) {
                try key.sign(unsigned.tbs, reason: reason)
            }.value
        } catch where SealedCAKey.isCancellation(error) {
            return false
        } catch {
            throw WritError("Couldn’t sign: \(error.localizedDescription) If this Mac’s fingerprints have changed, "
                + "its key no longer works: choose Reset This Mac in the menu and pair it again.")
        }
        decided(try await api.approve(g.id, certificate: unsigned.finish(signature: signature), leaseUntil: lease))
        return true
    }

    func deny(_ id: String, reason: String) async throws {
        guard let api, busy.insert(id).inserted else { return }
        defer { busy.remove(id) }
        decided(try await api.deny(id, reason: reason))
    }

    func revoke(_ id: String, reason: String) async throws {
        guard let api, busy.insert(id).inserted else { return }
        defer { busy.remove(id) }
        decided(try await api.revoke(id, reason: reason))
    }

    /// Shows a decision made here at once, without waiting to hear it back.
    private func decided(_ g: Grant) {
        Notifications.shared.withdraw(g.id)
        if details[g.id] != nil { details[g.id] = g }
        if let i = grants.firstIndex(where: { $0.id == g.id }) {
            if g.isActive { grants[i] = g } else { grants.remove(at: i) }
        }
    }

    // MARK: Windows

    func open(_ id: String) {
        if let g = grants.first(where: { $0.id == id }) {
            details[id] = g
        } else if details[id] == nil {
            guard let api else { return }
            Task {
                do {
                    details[id] = try await api.grant(id)
                    open(id)
                } catch {
                    offline = "Couldn’t open that request: \(error.localizedDescription)"
                }
            }
            return
        }
        if windows[id] == nil {
            let window = NSWindow(contentViewController: NSHostingController(rootView: GrantView(id: id).environmentObject(self)))
            window.title = "Access Request"
            window.styleMask = [.titled, .closable, .resizable]
            window.isReleasedWhenClosed = false
            window.center()
            windows[id] = window
            NotificationCenter.default.addObserver(forName: NSWindow.willCloseNotification, object: window, queue: .main) { [weak self] _ in
                MainActor.assumeIsolated {
                    self?.windows[id] = nil
                    self?.details[id] = nil
                }
            }
        }
        NSApp.activate()
        windows[id]?.makeKeyAndOrderFront(nil)
    }
}

extension Date {
    /// "15:04" today, else "Dec 24 at 15:04".
    var short: String {
        Calendar.current.isDateInToday(self)
            ? formatted(date: .omitted, time: .shortened)
            : formatted(.dateTime.month(.abbreviated).day().hour().minute())
    }
}
