import AppKit
import SwiftUI

// MARK: The menu

struct MenuView: View {
    @EnvironmentObject private var model: Model

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            switch model.phase {
            case .starting(let what):
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(what)
                }
            case .broken(let why):
                Label("Writ can’t start", systemImage: "exclamationmark.triangle.fill").font(.headline)
                Text(why).foregroundStyle(.secondary).textSelection(.enabled)
                Button("Try Again") { Task { await model.start() } }
            case .unpaired:
                PairView()
            case .paired:
                grants
            }
            Divider()
            footer
        }
        .fixedSize(horizontal: false, vertical: true)
        .padding(14)
        .frame(width: 340)
    }

    @ViewBuilder private var grants: some View {
        if let offline = model.offline {
            Label(offline, systemImage: "wifi.exclamationmark")
                .font(.callout).foregroundStyle(.orange)
        }
        if model.pending.isEmpty && model.active.isEmpty {
            Text("No agent has access, and none is waiting.").foregroundStyle(.secondary)
        }
        if !model.pending.isEmpty {
            section("Waiting on you", model.pending)
        }
        if !model.active.isEmpty {
            section("Has access", model.active)
        }
    }

    private func section(_ title: String, _ grants: [Grant]) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.subheadline.weight(.semibold)).foregroundStyle(.secondary)
            // Long lists scroll rather than run off the screen.
            if grants.count > 6 {
                ScrollView { rows(grants) }.frame(height: 300)
            } else {
                rows(grants)
            }
        }
    }

    private func rows(_ grants: [Grant]) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            ForEach(grants) { GrantRow(grant: $0) }
        }
    }

    private var footer: some View {
        HStack {
            if let approver = model.state?.pairing?.approver {
                Text("Paired as \(approver)").font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            Menu {
                if let key = model.state?.caKey.publicKey {
                    Button("Copy This Mac’s CA Key") { copy(key) }
                }
                if model.state != nil {
                    Button("Reset This Mac…") { confirmReset() }
                }
                Divider()
                Button("Quit Writ") { NSApp.terminate(nil) }
            } label: {
                Image(systemName: "ellipsis.circle").accessibilityLabel("More")
            }
            .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
        }
    }

    private func confirmReset() {
        let alert = NSAlert()
        alert.messageText = "Reset this Mac?"
        alert.informativeText = "This deletes its key and pairing. It can’t approve anything until you pair it again and your machines trust its new key."
        alert.addButton(withTitle: "Cancel")
        alert.addButton(withTitle: "Reset").hasDestructiveAction = true
        NSApp.activate()
        if alert.runModal() == .alertSecondButtonReturn { Task { await model.reset() } }
    }
}

private struct GrantRow: View {
    let grant: Grant
    @EnvironmentObject private var model: Model
    @State private var hovering = false

    /// Short enough to leave room for the time.
    private var machines: String {
        let all = grant.machines ?? grant.requestedMachines
        return all.count > 1 ? "\(all.count) machines" : machinesLabel(all)
    }

    var body: some View {
        Button { model.open(grant.id) } label: {
            VStack(alignment: .leading, spacing: 1) {
                Text(grant.name).lineLimit(2)
                Text("\(grant.agent) · \(machines) · until \((grant.expiresAt ?? grant.requestedExpiresAt).short)")
                    .font(.caption).foregroundStyle(.secondary).lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.vertical, 5).padding(.horizontal, 8)
            .background(hovering ? AnyShapeStyle(.quaternary) : AnyShapeStyle(.clear), in: .rect(cornerRadius: 6))
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .padding(.horizontal, -8)
        .onHover { hovering = $0 }
    }
}

private struct PairView: View {
    @EnvironmentObject private var model: Model
    @AppStorage("server") private var server = "https://writ.tailc38f.ts.net"
    @State private var code = ""
    @State private var error: String?
    @State private var pairing = false

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Pair this Mac").font(.headline)
            Text("Get a code by running this on the server:").foregroundStyle(.secondary)
            Text("writ-server approver pair macbook")
                .font(.callout.monospaced()).textSelection(.enabled)
            TextField("Server", text: $server)
            TextField("Pairing code", text: $code).onSubmit(pair)
            if let error { Text(error).foregroundStyle(.red).textSelection(.enabled) }
            Button(pairing ? "Pairing…" : "Pair", action: pair)
                .keyboardShortcut(.defaultAction)
                .disabled(pairing || server.isEmpty || code.isEmpty)
            if let key = model.state?.caKey.publicKey {
                Text("Each machine’s outpost must also trust this Mac’s CA key.")
                    .font(.callout).foregroundStyle(.secondary)
                Button("Copy CA Key") { copy(key) }
            }
        }
        .textFieldStyle(.roundedBorder)
    }

    private func pair() {
        guard !pairing else { return }
        pairing = true
        error = nil
        Task {
            defer { pairing = false }
            do { try await model.pair(server: server, code: code) } catch { self.error = error.localizedDescription }
        }
    }
}

private func copy(_ s: String) {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString(s, forType: .string)
}

// MARK: A request's window

struct GrantView: View {
    let id: String
    @EnvironmentObject private var model: Model

    var body: some View {
        Group {
            if let grant = model.details[id] {
                GrantDetail(grant: grant)
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(minWidth: 460, idealWidth: 520, minHeight: 420, idealHeight: 560)
    }
}

private struct GrantDetail: View {
    let grant: Grant
    @EnvironmentObject private var model: Model
    @State private var chosen: Set<String>
    @State private var length = Length.requested
    @State private var stopping: String? // the reason being typed to deny or revoke
    @State private var error: String?

    /// How long to grant.
    private enum Length: Hashable {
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

    init(grant: Grant) {
        self.grant = grant
        _chosen = State(initialValue: Set(grant.requestedMachines))
    }

    private var busy: Bool { model.busy.contains(grant.id) }
    private var everyMachine: Bool { grant.requestedMachines == [CertBuilder.allMachines] }

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    header
                    Text(grant.reason)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Divider()
                    if grant.isPending { terms } else { outcome }
                }
                .padding(20)
            }
            Divider()
            VStack(alignment: .leading, spacing: 10) {
                if let error { Text(error).foregroundStyle(.red).textSelection(.enabled) }
                actions
            }
            .padding(16)
        }
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(grant.name).font(.title2.weight(.semibold)).textSelection(.enabled)
            Text("\(grant.agent), asked \(grant.createdAt.formatted(.relative(presentation: .named)))")
                .foregroundStyle(.secondary)
        }
    }

    // MARK: Pending

    @ViewBuilder private var terms: some View {
        if everyMachine {
            Label("Every machine, including any you add later", systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)
        } else if grant.requestedMachines.count == 1 {
            LabeledContent("Machine", value: grant.requestedMachines[0])
        } else {
            VStack(alignment: .leading, spacing: 6) {
                Text("Machines")
                ForEach(grant.requestedMachines, id: \.self) { m in
                    Toggle(m, isOn: Binding(
                        get: { chosen.contains(m) },
                        set: { if $0 { chosen.insert(m) } else { chosen.remove(m) } }))
                }
            }
        }
        VStack(alignment: .leading, spacing: 6) {
            Picker("Access lasts", selection: $length) {
                Text(requestedLabel).tag(Length.requested)
                Divider()
                ForEach(Length.choices, id: \.self) { Text(Length.label($0)).tag(Length.hours($0)) }
            }
            .fixedSize()
            Text("The agent can extend it up to 7 days without asking again. You’ll be notified.")
                .font(.callout).foregroundStyle(.secondary)
        }
    }

    private var requestedLabel: String {
        let until = Approval.defaultLease(grant)
        return until == grant.requestedExpiresAt ? "As requested, until \(until.short)" : "1 hour (the requested end has passed)"
    }

    // MARK: Decided

    @ViewBuilder private var outcome: some View {
        let machines = machinesLabel(grant.machines ?? grant.requestedMachines)
        switch grant.state {
        case "active":
            Label("Approved on \(grant.approver ?? "another device")", systemImage: "checkmark.circle.fill").foregroundStyle(.green)
            LabeledContent("Machines", value: machines)
            if let until = grant.expiresAt { LabeledContent("Until", value: until.short) }
            if let limit = grant.extendableUntil { LabeledContent("Extendable to", value: limit.short) }
        case "denied":
            Label("Denied on \(grant.approver ?? "another device")", systemImage: "xmark.circle.fill").foregroundStyle(.red)
            if let why = grant.denyReason, !why.isEmpty { Text(why).textSelection(.enabled) }
        case "revoked":
            Label("Revoked on \(grant.revokedBy ?? "another device")", systemImage: "xmark.circle.fill").foregroundStyle(.red)
            if let why = grant.revokeReason, !why.isEmpty { Text(why).textSelection(.enabled) }
        case "lapsed":
            Label("This request ran out before anyone answered", systemImage: "clock")
        default:
            Label("This access has ended", systemImage: "clock")
        }
    }

    // MARK: Buttons

    @ViewBuilder private var actions: some View {
        if let reason = stopping {
            let verb = grant.isPending ? "Deny" : "Revoke"
            HStack {
                TextField("Reason, shown to the agent (optional)", text: Binding(get: { reason }, set: { stopping = $0 }))
                    .textFieldStyle(.roundedBorder)
                    .onSubmit(stop)
                Button("Cancel") { stopping = nil }.keyboardShortcut(.cancelAction)
                Button(verb, role: .destructive, action: stop).disabled(busy)
            }
        } else if grant.isPending {
            HStack {
                Button("Deny…") { stopping = "" }.disabled(busy)
                Spacer()
                if busy { ProgressView().controlSize(.small) }
                Button { approve() } label: { Label("Approve", systemImage: "touchid") }
                    .buttonStyle(.borderedProminent)
                    .disabled(busy || chosen.isEmpty)
            }
        } else if grant.isActive {
            HStack {
                Button("Revoke Access…", role: .destructive) { stopping = "" }.disabled(busy)
                Spacer()
            }
        }
    }

    private func approve() {
        error = nil
        Task {
            do {
                _ = try await model.approve(grant, machines: Array(chosen), until: length.until(grant))
            } catch {
                self.error = error.localizedDescription
            }
        }
    }

    private func stop() {
        guard let reason = stopping else { return }
        error = nil
        Task {
            do {
                if grant.isPending { try await model.deny(grant.id, reason: reason) } else { try await model.revoke(grant.id, reason: reason) }
                stopping = nil
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}
