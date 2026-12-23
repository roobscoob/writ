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

// MARK: The window for access already decided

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
        .frame(minWidth: 420, idealWidth: 480, minHeight: 320, idealHeight: 420)
    }
}

private struct GrantDetail: View {
    let grant: Grant
    @EnvironmentObject private var model: Model
    @State private var stopping: String? // the reason being typed to revoke
    @State private var busy = false
    @State private var error: String?

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    header
                    Text(grant.reason)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Divider()
                    outcome
                }
                .padding(20)
            }
            if grant.isActive || error != nil {
                Divider()
                VStack(alignment: .leading, spacing: 10) {
                    if let error { Text(error).foregroundStyle(.red).textSelection(.enabled) }
                    actions
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(16)
            }
        }
    }

    private var header: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(grant.name).font(.title2.weight(.semibold)).textSelection(.enabled)
            Text("\(grant.agent), asked \(grant.createdAt.formatted(.relative(presentation: .named)))")
                .foregroundStyle(.secondary)
        }
    }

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
            HStack {
                TextField("Reason, shown to the agent (optional)", text: Binding(get: { reason }, set: { stopping = $0 }))
                    .textFieldStyle(.roundedBorder)
                    .onSubmit(revoke)
                Button("Cancel") { stopping = nil }.keyboardShortcut(.cancelAction)
                Button("Revoke", role: .destructive, action: revoke).disabled(busy)
            }
        } else if grant.isActive {
            Button("Revoke Access…", role: .destructive) { stopping = "" }
        }
    }

    private func revoke() {
        guard let reason = stopping, !busy else { return }
        busy = true
        error = nil
        Task {
            defer { busy = false }
            do {
                try await model.revoke(grant.id, reason: reason)
                stopping = nil
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}
