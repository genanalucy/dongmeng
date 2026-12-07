import Foundation
import CryptoKit

/// 通过 Apple 登录用的一次性 nonce：原始值发给后端，SHA-256 十六进制小写交给 Apple。
public struct AppleNonce: Sendable, Equatable {
    public let raw: String
    public var hashed: String { Self.sha256Hex(raw) }

    public init(raw: String) { self.raw = raw }

    public static func random(length: Int = 32) -> AppleNonce {
        let charset = Array("0123456789ABCDEFGHIJKLMNOPQRSTUVXYZabcdefghijklmnopqrstuvwxyz-._")
        var generator = SystemRandomNumberGenerator()
        return AppleNonce(raw: String((0..<length).map { _ in charset.randomElement(using: &generator)! }))
    }

    public static func sha256Hex(_ value: String) -> String {
        SHA256.hash(data: Data(value.utf8)).map { String(format: "%02x", $0) }.joined()
    }
}
