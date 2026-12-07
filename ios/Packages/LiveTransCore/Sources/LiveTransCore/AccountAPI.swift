import Foundation

// 账户中心用到的接口。字段名对照 livetrans-backend（cloud-api 备份）的
// internal/http/business.go：devices / accountOverview / accountUsage / accountIdentityProfile / deleteAccount。

/// 登录过这个账户的设备（后端按翻译会话里的 install_id 记）。
public struct CloudDevice: Decodable, Equatable, Sendable, Identifiable {
    public var id: String
    public var installId: String
    public var lastSeenAt: Date
    public var createdAt: Date

    public init(id: String, installId: String, lastSeenAt: Date, createdAt: Date) {
        self.id = id
        self.installId = installId
        self.lastSeenAt = lastSeenAt
        self.createdAt = createdAt
    }
}

/// GET /account/overview：用户名、当前权益、累计用量。后端不在这里给邮箱和手机号。
public struct AccountOverview: Decodable, Equatable, Sendable {
    public struct Entitlement: Decodable, Equatable, Sendable {
        /// `trial`（注册送的 3 天）或 `package`（兑换码 / 套餐）。没有权益时为 nil。
        public var kind: String?
        public var startsAt: Date?
        public var expiresAt: Date?
        public var active: Bool
        public var remainingSeconds: Int

        public init(kind: String? = nil, startsAt: Date? = nil, expiresAt: Date? = nil, active: Bool = false, remainingSeconds: Int = 0) {
            self.kind = kind
            self.startsAt = startsAt
            self.expiresAt = expiresAt
            self.active = active
            self.remainingSeconds = remainingSeconds
        }

        public init(from decoder: Decoder) throws {
            let c = try decoder.container(keyedBy: CodingKeys.self)
            let kind = try c.decodeIfPresent(String.self, forKey: .kind)
            self.kind = kind?.isEmpty == false ? kind : nil
            // Go 的零时间（0001-01-01）表示没有，当 nil 处理。
            startsAt = Self.real(try? c.decodeIfPresent(Date.self, forKey: .startsAt))
            expiresAt = Self.real(try? c.decodeIfPresent(Date.self, forKey: .expiresAt))
            active = try c.decodeIfPresent(Bool.self, forKey: .active) ?? false
            remainingSeconds = try c.decodeIfPresent(Int.self, forKey: .remainingSeconds) ?? 0
        }

        private enum CodingKeys: String, CodingKey { case kind, startsAt, expiresAt, active, remainingSeconds }

        private static func real(_ date: Date?) -> Date? {
            guard let date, date.timeIntervalSince1970 > 0 else { return nil }
            return date
        }
    }

    public struct Usage: Decodable, Equatable, Sendable {
        public var audioSeconds: Int
        public var sessionCount: Int
        public var lastUsedAt: Date?

        public init(audioSeconds: Int = 0, sessionCount: Int = 0, lastUsedAt: Date? = nil) {
            self.audioSeconds = audioSeconds
            self.sessionCount = sessionCount
            self.lastUsedAt = lastUsedAt
        }
    }

    public var username: String
    public var entitlement: Entitlement
    public var usage: Usage

    public init(username: String, entitlement: Entitlement = .init(), usage: Usage = .init()) {
        self.username = username
        self.entitlement = entitlement
        self.usage = usage
    }
}

/// GET /account/usage 的一行：一次翻译会话的时长和语言。
public struct AccountUsageItem: Decodable, Equatable, Sendable, Identifiable {
    public var sessionId: String
    public var startedAt: Date
    public var endedAt: Date?
    public var durationSeconds: Int
    public var sourceLanguage: String?
    public var targetLanguage: String?
    public var id: String { sessionId }

    public init(sessionId: String, startedAt: Date, endedAt: Date? = nil, durationSeconds: Int,
                sourceLanguage: String? = nil, targetLanguage: String? = nil) {
        self.sessionId = sessionId
        self.startedAt = startedAt
        self.endedAt = endedAt
        self.durationSeconds = durationSeconds
        self.sourceLanguage = sourceLanguage
        self.targetLanguage = targetLanguage
    }
}

/// GET /account/identity：本人看得到的登录身份。手机号只给打码后的。
public struct AccountIdentity: Decodable, Equatable, Sendable {
    public var username: String
    public var email: String
    public var maskedPhone: String?

    public init(username: String, email: String, maskedPhone: String? = nil) {
        self.username = username
        self.email = email
        self.maskedPhone = maskedPhone
    }
}

extension CloudAPIClient {
    public func devices() async throws -> [CloudDevice] {
        struct Result: Decodable { let devices: [CloudDevice] }
        let result: Result = try await send("users/me/devices", method: "GET", body: Optional<String>.none)
        return result.devices
    }

    public func accountOverview() async throws -> AccountOverview {
        try await send("account/overview", method: "GET", body: Optional<String>.none)
    }

    /// 分页取翻译会话记录。后端要求两个参数都带：limit 1...50，offset ≥ 0。
    public func accountUsage(limit: Int = 20, offset: Int = 0) async throws -> [AccountUsageItem] {
        struct Result: Decodable { let usage: [AccountUsageItem]? }
        let result: Result = try await send("account/usage", method: "GET", body: Optional<String>.none,
                                            query: [URLQueryItem(name: "limit", value: String(min(max(limit, 1), 50))),
                                                    URLQueryItem(name: "offset", value: String(max(offset, 0)))])
        return result.usage ?? []
    }

    public func accountIdentity() async throws -> AccountIdentity {
        try await send("account/identity", method: "GET", body: Optional<String>.none)
    }

    /// 注销账户：DELETE /account，正文带当前用户名做确认，成功 204。
    /// 用户名不对返回 409 `conflict`；管理员账户 403 `forbidden`。成功后本机令牌一起清掉。
    public func deleteAccount(confirmingUsername username: String) async throws {
        struct Body: Encodable { let username: String }
        try await sendNoContent("account", method: "DELETE", body: Body(username: username))
        clearTokens()
    }
}
