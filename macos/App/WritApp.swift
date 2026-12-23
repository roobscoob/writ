import AppKit
import SwiftUI

@main
struct WritApp: App {
    @NSApplicationDelegateAdaptor private var delegate: AppDelegate
    @ObservedObject private var model = Model.shared

    var body: some Scene {
        MenuBarExtra {
            MenuView().environmentObject(model)
        } label: {
            // How many agents are waiting, beside the key.
            if model.pending.isEmpty {
                Image(systemName: model.offline == nil ? "key.horizontal" : "key.horizontal.slash")
                    .accessibilityLabel("Writ")
            } else {
                Image(systemName: "key.horizontal.fill")
                Text("\(model.pending.count)").accessibilityLabel("\(model.pending.count) waiting in Writ")
            }
        }
        .menuBarExtraStyle(.window)
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_: Notification) {
        // A held-open request doesn't survive sleep; don't wait for it to time out.
        NSWorkspace.shared.notificationCenter.addObserver(
            forName: NSWorkspace.didWakeNotification, object: nil, queue: .main
        ) { _ in MainActor.assumeIsolated { Model.shared.poll() } }
        // Apart, since the first waits for an answer to macOS's permission prompt.
        Task { await Notifications.shared.start() }
        Task { await Model.shared.start() }
    }
}
