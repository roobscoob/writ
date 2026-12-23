import Foundation

/// The XPC service of the root helper that keeps the approver's state (the
/// sealed CA key and the server token) where only the app can get it. It
/// answers only the build of the app it was built with; see Helper/main.swift.
let helperServiceName = "ly.hall.writ.approver-helper"

@objc protocol HelperProtocol {
    /// The calling user's saved state, or nil if there's none.
    func load(reply: @escaping (Data?, String?) -> Void)
    /// Replaces the calling user's state; nil deletes it.
    func save(_ state: Data?, reply: @escaping (String?) -> Void)
}
