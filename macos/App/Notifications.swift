import UserNotifications

/// Says when an agent extends access it already has. Requests don't come this
/// way: they come up on screen (Popup).
@MainActor
final class Notifications: NSObject, UNUserNotificationCenterDelegate {
    static let shared = Notifications()

    private let center = UNUserNotificationCenter.current()

    func start() async {
        center.delegate = self
        _ = try? await center.requestAuthorization(options: [.alert])
    }

    func extended(_ g: Grant) {
        guard let until = g.expiresAt else { return }
        let content = UNMutableNotificationContent()
        content.title = "\(g.agent) extended its access"
        content.subtitle = g.name
        content.body = "\(machinesLabel(g.machines ?? g.requestedMachines)), now until \(until.short)"
        center.add(UNNotificationRequest(identifier: g.id, content: content, trigger: nil))
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions { [.banner, .list] }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let id = response.notification.request.identifier
        await MainActor.run { Model.shared.open(id) }
    }
}
