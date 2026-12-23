import AppKit
import LocalAuthentication
import LocalAuthenticationEmbeddedUI
import SwiftUI

/// The request that's up on screen: a panel over whatever you're doing, with
/// Touch ID live inside it, so one touch approves. Several requests take turns,
/// oldest first.
@MainActor
final class Popup: ObservableObject {
    static let shared = Popup()

    enum Phase: Equatable {
        /// Touch ID is listening (or about to: see `settle`).
        case ready
        /// Touch ID stopped listening; a click starts it again.
        case paused(String?)
        case working
        case done(approved: Bool, String)
    }

    @Published private(set) var grant: Grant?
    @Published private(set) var phase = Phase.ready
    /// What Touch ID is asked through; a new one for each attempt.
    @Published private(set) var context = LAContext()
    /// Requests waiting behind this one.
    @Published private(set) var behind = 0
    @Published var machines: Set<String> = []
    @Published var length = Length.requested

    private var queue: [Grant] = []
    /// Put off with Not Now: still in the menu, but not brought up again.
    private var putOff: Set<String> = []
    private var panel: Panel?

    /// Long enough that a touch meant for something else, as this appears,
    /// doesn't approve it.
    private static let settle = Duration.milliseconds(700)

    private init() {
        DistributedNotificationCenter.default().addObserver(
            forName: .init("com.apple.screenIsUnlocked"), object: nil, queue: .main
        ) { _ in MainActor.assumeIsolated { Popup.shared.resume() } }
    }

    // MARK: Which request

    /// Brings up requests not seen before, and drops ones decided elsewhere.
    func sync(_ pending: [Grant]) {
        let ids = Set(pending.map(\.id))
        putOff.formIntersection(ids)
        queue.removeAll { !ids.contains($0.id) }
        let known = Set(queue.map(\.id)).union(putOff).union([grant?.id].compactMap { $0 })
        queue += pending.filter { !known.contains($0.id) }.sorted { $0.serial < $1.serial }
        behind = queue.count
        if let g = grant {
            if !ids.contains(g.id), phase != .working, !isDone { decidedElsewhere(g) }
        } else {
            next()
        }
    }

    /// Brings up one request, from the menu.
    func show(_ g: Grant) {
        if grant?.id == g.id {
            present()
            return
        }
        putOff.remove(g.id)
        queue.removeAll { $0.id == g.id }
        if let current = grant, !isDone { queue.insert(current, at: 0) }
        queue.insert(g, at: 0)
        next()
    }

    func notNow() {
        if let g = grant { putOff.insert(g.id) }
        next()
    }

    private var isDone: Bool { if case .done = phase { true } else { false } }

    private func next() {
        stopListening()
        guard !queue.isEmpty else {
            grant = nil
            panel?.orderOut(nil)
            return
        }
        let g = queue.removeFirst()
        behind = queue.count
        machines = Set(g.requestedMachines)
        length = .requested
        grant = g
        present()
        listen()
    }

    private func finish(approved: Bool, _ text: String) {
        stopListening()
        phase = .done(approved: approved, text)
        let id = grant?.id
        Task {
            try? await Task.sleep(for: .seconds(1.3))
            if grant?.id == id, isDone { next() }
        }
    }

    private func decidedElsewhere(_ g: Grant) {
        stopListening()
        phase = .working
        Task {
            let now = try? await Model.shared.fetch(g.id)
            guard grant?.id == g.id else { return }
            let by = now?.approver ?? "another device"
            switch now?.state {
            case "active": finish(approved: true, "Approved on \(by)")
            case "denied": finish(approved: false, "Denied on \(by)")
            default: finish(approved: false, "This request is over")
            }
        }
    }

    // MARK: Touch ID

    /// Listens for a fingerprint, and approves on one.
    func listen() {
        guard let g = grant, !isDone else { return }
        stopListening()
        let context = LAContext()
        context.localizedFallbackTitle = "" // no password
        self.context = context // puts its view in the panel, which has to come first
        phase = .ready
        Task {
            try? await Task.sleep(for: Self.settle)
            guard self.context === context else { return }
            do {
                // Shown only if macOS puts up its own prompt instead.
                _ = try await context.evaluatePolicy(
                    .deviceOwnerAuthenticationWithBiometrics, localizedReason: "approve \(g.agent)’s access")
            } catch {
                guard self.context === context else { return }
                phase = .paused(Self.explain(error))
                return
            }
            guard self.context === context, grant?.id == g.id else { return }
            await approve(g, context)
        }
    }

    /// Starts listening again if something, like the lock screen, stopped it.
    func resume() {
        if case .paused = phase, panel?.isVisible == true { listen() }
    }

    private func stopListening() {
        context.invalidate()
        context = LAContext()
    }

    private static func explain(_ error: Error) -> String? {
        switch (error as? LAError)?.code {
        case .userCancel, .systemCancel, .appCancel, .userFallback, .notInteractive: nil
        case .biometryLockout: "Touch ID is locked after too many tries. Lock and unlock this Mac, or use your phone."
        case .biometryNotAvailable: "Touch ID isn’t available, perhaps because the lid is closed. Use your phone."
        default: error.localizedDescription
        }
    }

    // MARK: Deciding

    private func approve(_ g: Grant, _ context: LAContext) async {
        phase = .working
        do {
            let done = try await Model.shared.approve(g, machines: Array(machines), until: length.until(g), context: context)
            finish(approved: true, "Approved until \((done.expiresAt ?? length.until(g)).short)")
        } catch {
            phase = .paused(error.localizedDescription)
        }
    }

    func deny(reason: String = "") {
        guard let g = grant, phase != .working, !isDone else { return }
        stopListening()
        phase = .working
        Task {
            do {
                try await Model.shared.deny(g.id, reason: reason)
                finish(approved: false, "Denied")
            } catch {
                phase = .paused(error.localizedDescription)
            }
        }
    }

    func denyWithReason() {
        let alert = NSAlert()
        alert.messageText = "Why not?"
        alert.informativeText = "The agent sees this."
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        field.placeholderString = "Reason"
        alert.accessoryView = field
        alert.addButton(withTitle: "Deny")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = field
        alert.window.level = .modalPanel + 1
        NSApp.activate()
        if alert.runModal() == .alertFirstButtonReturn { deny(reason: field.stringValue) } else { resume() }
    }

    // MARK: The panel

    /// Takes the keyboard without bringing the app forward, so what you were
    /// doing is still in front when it goes.
    private final class Panel: NSPanel {
        override var canBecomeKey: Bool { true }
    }

    private func present() {
        if panel == nil {
            let p = Panel(
                contentRect: .zero, styleMask: [.titled, .fullSizeContentView, .nonactivatingPanel], backing: .buffered, defer: false)
            p.titlebarAppearsTransparent = true
            p.titleVisibility = .hidden
            p.title = "Writ"
            p.isMovableByWindowBackground = true
            p.isFloatingPanel = true
            p.level = .modalPanel
            p.hidesOnDeactivate = false
            p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
            p.animationBehavior = .alertPanel
            let host = NSHostingController(rootView: PopupView().environmentObject(self))
            host.sizingOptions = .preferredContentSize
            host.safeAreaRegions = [] // no gap for the hidden title bar
            p.contentViewController = host
            panel = p
        }
        guard let panel else { return }
        if !panel.isVisible, let view = panel.contentViewController?.view {
            // On the screen you're using, a little above the middle.
            let mouse = NSEvent.mouseLocation
            let screen = NSScreen.screens.first { $0.frame.contains(mouse) } ?? NSScreen.main
            panel.setContentSize(view.fittingSize)
            if let area = screen?.visibleFrame {
                panel.setFrameOrigin(NSPoint(
                    x: area.midX - panel.frame.width / 2,
                    y: area.midY - panel.frame.height / 2 + area.height * 0.06))
            }
        }
        panel.orderFrontRegardless()
        panel.makeKey()
    }
}

/// How long to grant.
enum Length: Hashable {
    case requested
    case hours(Double)

    static let choices = [0.25, 0.5, 1, 2, 4, 8, 24, 72, 168]

    func until(_ g: Grant) -> Date {
        switch self {
        case .requested: Approval.defaultLease(g)
        case .hours(let h): .now.addingTimeInterval(h * 3600)
        }
    }

    static func label(_ h: Double) -> String {
        Duration.seconds(h * 3600).formatted(.units(allowed: [.days, .hours, .minutes], width: .wide))
    }
}

struct PopupView: View {
    @EnvironmentObject private var popup: Popup

    var body: some View {
        Group {
            if let g = popup.grant { request(g) }
        }
        .frame(width: 400)
    }

    private func request(_ g: Grant) -> some View {
        VStack(spacing: 16) {
            VStack(spacing: 8) {
                Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 60, height: 60).accessibilityHidden(true)
                Text("\(g.agent) wants to use \(machinesLabel(g.requestedMachines))")
                    .font(.title3.weight(.semibold))
                    .multilineTextAlignment(.center)
                    .fixedSize(horizontal: false, vertical: true)
            }
            details(g)
            terms(g)
            status
            buttons
        }
        .padding(.horizontal, 22).padding(.top, 26).padding(.bottom, 18)
    }

    private func details(_ g: Grant) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(g.name).font(.headline).fixedSize(horizontal: false, vertical: true)
            // As tall as its text, up to a point; then it scrolls.
            ViewThatFits(in: .vertical) {
                reason(g)
                ScrollView { reason(g) }
            }
            .frame(maxHeight: 150)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(.quaternary.opacity(0.5), in: .rect(cornerRadius: 12))
    }

    private func reason(_ g: Grant) -> some View {
        Text(g.reason).font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
            .frame(maxWidth: .infinity, alignment: .leading)
            .fixedSize(horizontal: false, vertical: true)
    }

    private func terms(_ g: Grant) -> some View {
        HStack(spacing: 8) {
            if g.requestedMachines == [CertBuilder.allMachines] {
                Label("Every machine", systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
            } else if g.requestedMachines.count > 1 {
                Menu {
                    ForEach(g.requestedMachines, id: \.self) { m in
                        Toggle(m, isOn: Binding(
                            get: { popup.machines.contains(m) },
                            set: { on in
                                if on { popup.machines.insert(m) } else if popup.machines.count > 1 { popup.machines.remove(m) }
                            }))
                    }
                } label: {
                    Text(popup.machines.count == g.requestedMachines.count
                        ? "All \(g.requestedMachines.count) machines" : "\(popup.machines.count) of \(g.requestedMachines.count) machines")
                }
            }
            Menu {
                Picker("Access lasts", selection: $popup.length) {
                    Text("As requested, until \(Approval.defaultLease(g).short)").tag(Length.requested)
                    ForEach(Length.choices, id: \.self) { Text(Length.label($0)).tag(Length.hours($0)) }
                }
                .pickerStyle(.inline).labelsHidden()
                Section("The agent can extend it up to 7 days. You’ll be notified.") {}
            } label: {
                Text("Until \(popup.length.until(g).short)")
            }
        }
        .fixedSize()
        .disabled(busy)
    }

    private var busy: Bool {
        switch popup.phase {
        case .working, .done: true
        default: false
        }
    }

    /// The size macOS draws its small fingerprint, whatever frame it's given.
    /// The other states match it, so nothing moves as they change.
    private let icon: CGFloat = 32

    private var status: some View {
        VStack(spacing: 8) {
            switch popup.phase {
            case .ready:
                TouchID(context: popup.context).id(ObjectIdentifier(popup.context)).frame(width: icon, height: icon)
                Text("Touch ID to approve").foregroundStyle(.secondary)
            case .paused(let why):
                Button { popup.listen() } label: {
                    Image(systemName: "touchid").font(.system(size: 28)).foregroundStyle(.secondary).frame(width: icon, height: icon)
                }
                .buttonStyle(.plain)
                Text(why ?? "Click to use Touch ID").foregroundStyle(why == nil ? AnyShapeStyle(.secondary) : AnyShapeStyle(.red))
                    .multilineTextAlignment(.center).fixedSize(horizontal: false, vertical: true)
            case .working:
                ProgressView().controlSize(.small).frame(width: icon, height: icon)
                Text("One moment…").foregroundStyle(.secondary)
            case .done(let approved, let text):
                Image(systemName: approved ? "checkmark.circle.fill" : "xmark.circle.fill")
                    .font(.system(size: 28)).foregroundStyle(approved ? .green : .red).frame(width: icon, height: icon)
                Text(text)
            }
        }
        .font(.callout)
    }

    private var buttons: some View {
        HStack {
            Menu("Deny") {
                Button("Deny with a Reason…") { popup.denyWithReason() }
            } primaryAction: {
                popup.deny()
            }
            .fixedSize()
            Spacer()
            if popup.behind > 0 {
                Text("\(popup.behind) more waiting").font(.caption).foregroundStyle(.secondary)
                Spacer()
            }
            Button("Not Now") { popup.notNow() }.keyboardShortcut(.cancelAction)
        }
        .disabled(busy)
    }
}

/// Touch ID's own fingerprint, in the panel in place of macOS's prompt.
private struct TouchID: NSViewRepresentable {
    let context: LAContext

    func makeNSView(context _: Context) -> LAAuthenticationView {
        LAAuthenticationView(context: context, controlSize: .small)
    }

    func updateNSView(_: LAAuthenticationView, context _: Context) {}
}
