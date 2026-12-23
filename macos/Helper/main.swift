// writ's Mac approver helper: a root LaunchDaemon that holds the approver's
// state in a folder only root can read, and gives it only to the app.
//
// Without an Apple Developer membership the app can't have a keychain group
// of its own, and anything the app could read as the logged-in user, any agent
// running as that user could too. So the state is here, and XPC checks the
// caller's code signature: it must be the exact build (cdhash) this helper was
// built with. The app has the hardened runtime, so other processes can't
// debug it or load code into it.
import Foundation

let stateDirectory = URL(fileURLWithPath: "/Library/Application Support/writ-approver", isDirectory: true)

final class Helper: NSObject, HelperProtocol, NSXPCListenerDelegate {
    func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection) -> Bool {
        connection.exportedInterface = NSXPCInterface(with: HelperProtocol.self)
        connection.exportedObject = self
        connection.resume()
        return true
    }

    /// One file per user.
    private func path() throws -> URL {
        guard let connection = NSXPCConnection.current() else { throw CocoaError(.fileNoSuchFile) }
        return stateDirectory.appending(path: "\(connection.effectiveUserIdentifier).json")
    }

    func load(reply: @escaping (Data?, String?) -> Void) {
        do {
            reply(try Data(contentsOf: try path()), nil)
        } catch CocoaError.fileReadNoSuchFile {
            reply(nil, nil)
        } catch {
            reply(nil, error.localizedDescription)
        }
    }

    func save(_ state: Data?, reply: @escaping (String?) -> Void) {
        do {
            let path = try path()
            if let state {
                guard state.count < 1 << 20 else { throw CocoaError(.fileWriteOutOfSpace) }
                // umask makes the file, and the temporary one behind an atomic
                // write, root's alone.
                try state.write(to: path, options: .atomic)
            } else if FileManager.default.fileExists(atPath: path.path) {
                try FileManager.default.removeItem(at: path)
            }
            reply(nil)
        } catch {
            reply(error.localizedDescription)
        }
    }
}

umask(0o077)
do {
    try FileManager.default.createDirectory(
        at: stateDirectory, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
} catch {
    FileHandle.standardError.write(Data("writ-approver-helper: \(error)\n".utf8))
    exit(1)
}
let helper = Helper()
let listener = NSXPCListener(machServiceName: helperServiceName)
listener.setConnectionCodeSigningRequirement("cdhash H\"\(appCDHash)\"") // from the build
listener.delegate = helper
listener.resume()
dispatchMain()
