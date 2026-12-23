import CryptoKit
import Foundation
import LocalAuthentication
import Security

/// The Mac's CA key: RSA-4096, since that's what every agent's OpenSSH can
/// read in a certificate, and the Secure Enclave can't hold one. So it's kept
/// encrypted to an ML-KEM-1024 key that is in the Secure Enclave, whose every
/// use needs a fingerprint enrolled when it was made: no password, and no
/// fingerprint added later. The RSA key is in memory only while it signs.
struct SealedCAKey: Codable, Equatable {
    /// authorized_keys form.
    var publicKey: String
    /// The Secure Enclave key's handle: useless on another Mac.
    var enclaveKey: Data
    /// The shared secret, encapsulated to the enclave key.
    var encapsulated: Data
    /// The RSA key (PKCS#1), under AES-256-GCM with the shared secret.
    var sealed: Data

    private static let bits = 4096

    /// Makes a CA key. This asks for nothing; using it does.
    static func create() throws -> SealedCAKey {
        guard SecureEnclave.isAvailable else { throw WritError("This Mac has no Secure Enclave") }
        var error: Unmanaged<CFError>?
        guard let access = SecAccessControlCreateWithFlags(
            nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly, [.privateKeyUsage, .biometryCurrentSet], &error
        ) else { throw error!.takeRetainedValue() }
        let enclaveKey = try SecureEnclave.MLKEM1024.PrivateKey(accessControl: access)

        let attributes: [CFString: Any] = [kSecAttrKeyType: kSecAttrKeyTypeRSA, kSecAttrKeySizeInBits: bits]
        guard let rsa = SecKeyCreateRandomKey(attributes as CFDictionary, &error),
              let rsaPublic = SecKeyCopyPublicKey(rsa),
              let publicDER = SecKeyCopyExternalRepresentation(rsaPublic, &error) as Data?,
              var privateDER = SecKeyCopyExternalRepresentation(rsa, &error) as Data?
        else { throw error?.takeRetainedValue() as Error? ?? WritError("Couldn't make an RSA key") }
        defer { privateDER.resetBytes(in: 0..<privateDER.count) }

        let publicKey = try SSHPublicKey(pkcs1: publicDER)
        let secret = try enclaveKey.publicKey.encapsulate()
        let box = try AES.GCM.seal(
            privateDER, using: wrappingKey(secret.sharedSecret), authenticating: publicKey.blob)
        return SealedCAKey(
            publicKey: publicKey.authorizedKey, enclaveKey: enclaveKey.dataRepresentation,
            encapsulated: secret.encapsulated, sealed: box.combined!)
    }

    /// Signs data after a Touch ID prompt that says reason. Returns the raw
    /// PKCS#1 v1.5 SHA-512 signature. Blocks: call it off the main thread.
    func sign(_ data: Data, reason: String) throws -> Data {
        let context = LAContext()
        context.localizedReason = reason
        context.localizedFallbackTitle = "" // no "Use Password…"
        let publicBlob = try SSHPublicKey(line: publicKey).blob

        let enclaveKey = try SecureEnclave.MLKEM1024.PrivateKey(
            dataRepresentation: enclaveKey, authenticationContext: context)
        let secret = try enclaveKey.decapsulate(encapsulated)
        var privateDER = try AES.GCM.open(
            AES.GCM.SealedBox(combined: sealed), using: Self.wrappingKey(secret), authenticating: publicBlob)
        defer { privateDER.resetBytes(in: 0..<privateDER.count) }

        var error: Unmanaged<CFError>?
        let attributes: [CFString: Any] = [
            kSecAttrKeyType: kSecAttrKeyTypeRSA, kSecAttrKeyClass: kSecAttrKeyClassPrivate,
            kSecAttrKeySizeInBits: Self.bits,
        ]
        guard let rsa = SecKeyCreateWithData(privateDER as CFData, attributes as CFDictionary, &error),
              let signature = SecKeyCreateSignature(rsa, .rsaSignatureMessagePKCS1v15SHA512, data as CFData, &error)
        else { throw error!.takeRetainedValue() }
        return signature as Data
    }

    private static func wrappingKey(_ secret: SymmetricKey) -> SymmetricKey {
        HKDF<SHA512>.deriveKey(inputKeyMaterial: secret, info: Data("writ mac approver: CA key v1".utf8), outputByteCount: 32)
    }

    /// Whether error is the person dismissing the Touch ID prompt.
    static func isCancellation(_ error: Error) -> Bool {
        var e: NSError? = error as NSError
        while let current = e {
            if current.domain == LAError.errorDomain,
               [LAError.userCancel, .systemCancel, .appCancel, .userFallback].contains(where: { $0.rawValue == current.code }) {
                return true
            }
            if current.domain == NSOSStatusErrorDomain, current.code == Int(errSecUserCanceled) { return true }
            e = current.userInfo[NSUnderlyingErrorKey] as? NSError
        }
        return false
    }
}
