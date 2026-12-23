import Foundation

/// What approving grants, by the same rules as the Android app (Decisions.kt).
enum Approval {
    /// How far the agent may extend access without asking: the certificate's
    /// lifetime.
    static let extensionCeiling: TimeInterval = 7 * 24 * 3600
    /// What's offered when the requested end has already passed.
    static let fallbackLease: TimeInterval = 3600

    /// The requested end, or an hour from now if that has passed or is under a
    /// minute away.
    static func defaultLease(_ g: Grant, now: Date = .now) -> Date {
        g.requestedExpiresAt > now.addingTimeInterval(60) ? g.requestedExpiresAt : now.addingTimeInterval(fallbackLease)
    }

    /// The certificate runs to the ceiling; the server ends access at the
    /// lease, which the agent may move up to the ceiling.
    static func certificate(for g: Grant, machines: [String], until: Date, caKey: SSHPublicKey, now: Date = .now) throws
        -> (unsigned: CertBuilder.Unsigned, lease: Date) {
        let ceiling = now.addingTimeInterval(extensionCeiling)
        let lease = min(until, ceiling)
        guard lease > now else { throw WritError("That end time has already passed") }
        let unsigned = try CertBuilder.build(
            agentKey: SSHPublicKey(line: g.publicKey), caKey: caKey,
            terms: .init(
                grantID: g.id, serial: g.serial, machines: machines,
                validAfter: UInt64(now.timeIntervalSince1970 - CertBuilder.backdate),
                validBefore: UInt64(ceiling.timeIntervalSince1970)))
        // Whole seconds, rounded down, so it's never past the certificate.
        return (unsigned, Date(timeIntervalSince1970: lease.timeIntervalSince1970.rounded(.down)))
    }
}

func machinesLabel(_ machines: [String]) -> String {
    machines == [CertBuilder.allMachines] ? "every machine" : machines.formatted(.list(type: .and))
}
