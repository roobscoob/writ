import AppKit
import UserNotifications

/// Tells the person about requests. Clicking one opens it; it can be denied
/// from the notification, which only ever takes access away.
@MainActor
final class Notifications: NSObject, UNUserNotificationCenterDelegate {
    static let shared = Notifications()

    private let center = UNUserNotificationCenter.current()
    private let requestCategory = "request"
    private let denyAction = "deny"

    func start() async {
        center.delegate = self
        let deny = UNTextInputNotificationAction(
            identifier: denyAction, title: "Deny…", options: .destructive,
            textInputButtonTitle: "Deny", textInputPlaceholder: "Reason (optional)")
        center.setNotificationCategories([
            UNNotificationCategory(identifier: requestCategory, actions: [deny], intentIdentifiers: []),
        ])
        do {
            _ = try await center.requestAuthorization(options: [.alert, .sound, .badge])
        } catch {
            NSLog("notifications: %@", error.localizedDescription)
        }
    }

    /// A new request. Without permission to notify, it opens by itself instead
    /// of waiting unseen.
    func request(_ g: Grant) {
        Task {
            let settings = await center.notificationSettings()
            guard settings.authorizationStatus == .authorized else {
                Model.shared.open(g.id)
                return
            }
            // Still up from before a restart: don't sound again.
            if await center.deliveredNotifications().contains(where: { $0.request.identifier == g.id }) { return }
            post(g.id, title: "\(g.agent) is waiting on you", subtitle: g.name,
                 body: "\(machinesLabel(g.requestedMachines)), until \(g.requestedExpiresAt.short)", category: requestCategory)
        }
    }

    func extended(_ g: Grant) {
        guard let until = g.expiresAt else { return }
        post(g.id + " extended", title: "\(g.agent) extended its access", subtitle: g.name,
             body: "\(machinesLabel(g.machines ?? g.requestedMachines)), now until \(until.short)", category: "")
    }

    func withdraw(_ id: String) {
        center.removeDeliveredNotifications(withIdentifiers: [id])
        center.removePendingNotificationRequests(withIdentifiers: [id])
    }

    private func post(_ id: String, title: String, subtitle: String, body: String, category: String) {
        let content = UNMutableNotificationContent()
        content.title = title
        content.subtitle = subtitle
        content.body = body
        content.sound = category.isEmpty ? nil : .default
        content.categoryIdentifier = category
        center.add(UNNotificationRequest(identifier: id, content: content, trigger: nil)) { error in
            if let error { NSLog("notification: %@", error.localizedDescription) }
        }
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions { [.banner, .list, .sound] }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        let id = String(response.notification.request.identifier.prefix { $0 != " " })
        let action = response.actionIdentifier
        let reason = (response as? UNTextInputNotificationResponse)?.userText ?? ""
        await MainActor.run {
            guard action == "deny" else {
                if action == UNNotificationDefaultActionIdentifier { Model.shared.open(id) }
                return
            }
            Task {
                // If it doesn't go through, the window shows the request to try again.
                do { try await Model.shared.deny(id, reason: reason) } catch { Model.shared.open(id) }
            }
        }
    }
}
