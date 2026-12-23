import Foundation

/// Which request the popup is showing, how far along it is, and what's waiting
/// behind it. The state of one request belongs to that request: the next always
/// starts from the beginning.
struct RequestQueue {
    enum Phase: Equatable {
        /// Touch ID is listening, or about to.
        case ready
        /// Touch ID stopped listening; a click starts it again.
        case paused(String?)
        /// Something is being signed or sent.
        case working
        case done(approved: Bool, String)

        var isDone: Bool { if case .done = self { true } else { false } }
    }

    struct Current: Equatable {
        let grant: Grant
        fileprivate(set) var phase = Phase.ready
    }

    enum Change: Equatable {
        case none
        /// A request came up.
        case started
        /// The one showing was decided on another device, or ran out.
        case endedElsewhere(Grant)
    }

    private(set) var current: Current?
    private(set) var waiting: [Grant] = []
    /// Put off with Not Now: not brought up again by itself.
    private var putOff: Set<String> = []
    /// Decided here. A list from the server that's a moment old can still have
    /// one as pending.
    private var settled: Set<String> = []

    /// Takes the server's pending requests: queues the new ones, and drops the
    /// ones that are gone.
    mutating func sync(_ pending: [Grant]) -> Change {
        let ids = Set(pending.map(\.id))
        putOff.formIntersection(ids)
        settled.formIntersection(ids.union([current?.grant.id].compactMap { $0 }))
        waiting.removeAll { !ids.contains($0.id) }
        let known = Set(waiting.map(\.id)).union(putOff).union(settled).union([current?.grant.id].compactMap { $0 })
        waiting += pending.filter { !known.contains($0.id) }.sorted { $0.serial < $1.serial }
        guard let current else { return advance() ? .started : .none }
        // While it's being decided here, that finds out by itself.
        if !ids.contains(current.grant.id), current.phase != .working, !current.phase.isDone {
            return .endedElsewhere(current.grant)
        }
        return .none
    }

    /// Brings g up now, ahead of whatever is showing.
    mutating func show(_ g: Grant) {
        guard current?.grant.id != g.id else { return }
        putOff.remove(g.id)
        waiting.removeAll { $0.id == g.id }
        if let current, !current.phase.isDone { waiting.insert(current.grant, at: 0) }
        waiting.insert(g, at: 0)
        advance()
    }

    mutating func putOffCurrent() {
        if let current { putOff.insert(current.grant.id) }
        advance()
    }

    /// Moves request id along. Does nothing if it's no longer the one showing.
    mutating func set(_ phase: Phase, for id: String) {
        guard current?.grant.id == id else { return }
        current?.phase = phase
        if phase.isDone { settled.insert(id) }
    }

    /// Goes on from request id once its outcome has been seen. Returns false
    /// if it isn't the one showing.
    mutating func leave(_ id: String) -> Bool {
        guard let current, current.grant.id == id, current.phase.isDone else { return false }
        advance()
        return true
    }

    /// Shows the next request, or nothing. Returns whether there was one.
    @discardableResult
    private mutating func advance() -> Bool {
        current = waiting.isEmpty ? nil : Current(grant: waiting.removeFirst())
        return current != nil
    }
}
