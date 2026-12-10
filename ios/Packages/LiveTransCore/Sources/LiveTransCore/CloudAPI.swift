import Foundation

// MARK: - 数据结构（dongmeng 仓库 cloud-api/API.md）

public struct AuthTokens: Codable, Equatable, Sendable {
    public var accessToken: String
    public var refreshToken: String
    public init(accessToken: String, refreshToken: String) {
        self.accessToken = accessToken
        self.refreshToken = refreshToken
    }
}

public struct CloudUser: Codable, Equatable, Sendable {
    public var id: String
    public var username: String
    public var email: String?
    /// `user` 或 `admin`。管理员不能在 App 里自助注销。
    public var role: String?

    public init(id: String, username: String, email: String? = nil, role: String? = nil) {
        self.id = id
        self.username = username
        self.email = email
        self.role = role
    }

    public var isAdmin: Bool { role == "admin" }
}

public struct TranslationSessionGrant: Codable, Equatable, Sendable {
    public var sessionId: String
    public var userId: String
    public var installId: String
    public var token: String
}

/// 当前订阅（后端 GET /subscriptions/current、POST /purchases/apple 返回）。
public struct CloudSubscription: Codable, Equatable, Sendable {
    public enum Plan: String, Codable, Sendable { case free, pro, max }
    public var plan: Plan
    public var productId: String?
    public var expiresAt: Date?
    public var originalTransactionId: String?

    public init(plan: Plan, productId: String? = nil, expiresAt: Date? = nil, originalTransactionId: String? = nil) {
        self.plan = plan
        self.productId = productId
        self.expiresAt = expiresAt
        self.originalTransactionId = originalTransactionId
    }

    public static let free = CloudSubscription(plan: .free)
}

public struct PurchaseSubmission: Decodable, Equatable, Sendable {
    public var subscription: CloudSubscription
    public var applied: Int
    public var skipped: Int
}

public struct CloudAPIError: Error, Equatable, CustomStringConvertible {
    public var statusCode: Int
    public var code: String
    public var description: String { "\(statusCode) \(code)" }

    /// 需要重新登录（refresh token 也失效了）。
    public var requiresLogin: Bool { statusCode == 401 }
}

/// 令牌保存位置。App 里用钥匙串实现，测试里用内存实现。
public protocol TokenStore: AnyObject, Sendable {
    func read() -> AuthTokens?
    func write(_ tokens: AuthTokens)
    func clear()
}

public final class InMemoryTokenStore: TokenStore, @unchecked Sendable {
    private var tokens: AuthTokens?
    private let lock = NSLock()
    public init(_ tokens: AuthTokens? = nil) { self.tokens = tokens }
    public func read() -> AuthTokens? { lock.withLock { tokens } }
    public func write(_ tokens: AuthTokens) { lock.withLock { self.tokens = tokens } }
    public func clear() { lock.withLock { tokens = nil } }
}

/// 发请求的最小接口，测试里替换成假的。
public protocol HTTPTransport: Sendable {
    func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse)
}

public struct URLSessionTransport: HTTPTransport {
    public init() {}
    public func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        let (data, response) = try await URLSession.shared.data(for: request)
        guard let http = response as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        return (data, http)
    }
}

// MARK: - 客户端

/// Cloud API 客户端。access token 过期时自动用 refresh token 换一次再重试。
public actor CloudAPIClient {
    public let baseURL: URL
    private let transport: HTTPTransport
    private let tokens: TokenStore
    private let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.keyEncodingStrategy = .convertToSnakeCase
        return e
    }()
    private let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        d.dateDecodingStrategy = .custom { decoder in
            let value = try decoder.singleValueContainer().decode(String.self)
            let withFraction = ISO8601DateFormatter()
            withFraction.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
            if let date = withFraction.date(from: value) ?? ISO8601DateFormatter().date(from: value) { return date }
            throw DecodingError.dataCorrupted(.init(codingPath: decoder.codingPath, debugDescription: "bad date \(value)"))
        }
        return d
    }()

    public init(baseURL: URL, tokens: TokenStore, transport: HTTPTransport = URLSessionTransport()) {
        self.baseURL = baseURL
        self.tokens = tokens
        self.transport = transport
    }

    /// 翻译服务的 WebSocket 地址：同一主机的 `/ws/translate`。
    public nonisolated var translationSocketURL: URL { Endpoints.translationSocketURL(for: baseURL) }

    /// Agent 在校验会话令牌之前，先检查 Cloud API 的 HTTP(S) Origin。
    public nonisolated func translationSocketRequest(token: String) -> URLRequest {
        var origin = URLComponents(url: baseURL, resolvingAgainstBaseURL: false)
        origin?.user = nil
        origin?.password = nil
        origin?.path = ""
        origin?.query = nil
        origin?.fragment = nil
        if (origin?.scheme == "https" && origin?.port == 443) ||
            (origin?.scheme == "http" && origin?.port == 80) {
            origin?.port = nil
        }

        var request = URLRequest(url: translationSocketURL, timeoutInterval: 15)
        request.setValue(origin?.string, forHTTPHeaderField: "Origin")
        request.setValue(AgentProtocol.subprotocols(token: token).joined(separator: ", "),
                         forHTTPHeaderField: "Sec-WebSocket-Protocol")
        return request
    }

    public var isLoggedIn: Bool { tokens.read() != nil }

    // 账户

    public func login(identifier: String, password: String) async throws {
        struct Body: Encodable { let identifier: String; let password: String }
        let result: AuthTokens = try await send("auth/login", method: "POST", body: Body(identifier: identifier, password: password), authorized: false)
        tokens.write(result)
    }

    /// 通过 Apple 登录：把系统给的身份令牌和原始 nonce 交给后端换我们自己的令牌。
    /// 返回 true 表示这次是新建账户（带 3 天试用）。
    @discardableResult
    public func signInWithApple(identityToken: String, rawNonce: String) async throws -> Bool {
        struct Body: Encodable { let identityToken: String; let nonce: String }
        struct Result: Decodable { let accessToken: String; let refreshToken: String; let created: Bool? }
        let result: Result = try await send("auth/apple", method: "POST", body: Body(identityToken: identityToken, nonce: rawNonce), authorized: false)
        tokens.write(AuthTokens(accessToken: result.accessToken, refreshToken: result.refreshToken))
        return result.created ?? false
    }

    public func logout() async {
        if let current = tokens.read() {
            struct Body: Encodable { let refreshToken: String }
            _ = try? await sendNoContent("auth/logout", method: "POST", body: Body(refreshToken: current.refreshToken))
        }
        tokens.clear()
    }

    public func me() async throws -> CloudUser {
        try await send("users/me", method: "GET", body: Optional<String>.none)
    }

    // 订阅

    /// 把 StoreKit 2 交易（jwsRepresentation）交给后端校验并开通权益；购买和恢复购买都用它。
    public func submitPurchases(signedTransactions: [String]) async throws -> PurchaseSubmission {
        struct Body: Encodable { let signedTransactions: [String] }
        return try await send("purchases/apple", method: "POST", body: Body(signedTransactions: signedTransactions))
    }

    public func currentSubscription() async throws -> CloudSubscription {
        try await send("subscriptions/current", method: "GET", body: Optional<String>.none)
    }

    // 语言

    /// 后端开通了实时语音翻译的语言（GET /api/v1/languages，公开接口，不带令牌）。
    public func languages() async throws -> SupportedLanguageList {
        try await send("languages", method: "GET", body: Optional<String>.none, authorized: false)
    }

    // 翻译会话

    public func createTranslationSession(installId: String) async throws -> TranslationSessionGrant {
        struct Body: Encodable { let installId: String }
        return try await send("translation-sessions", method: "POST", body: Body(installId: installId))
    }

    public func endTranslationSession(_ sessionId: String) async throws {
        try await sendNoContent("translation-sessions/\(sessionId)/end", method: "POST", body: Optional<String>.none)
    }

    public func recordUsage(sessionId: String, audioSeconds: Int, characters: Int) async throws {
        struct Body: Encodable { let sessionId: String; let audioSeconds: Int; let characters: Int }
        try await sendNoContent("usage-records", method: "POST", body: Body(sessionId: sessionId, audioSeconds: audioSeconds, characters: characters))
    }

    // MARK: 底层

    /// 同一模块里的分文件扩展（账户、历史）也走这里，所以不是 private。
    func send<Body: Encodable, Result: Decodable>(_ path: String, method: String, body: Body?, authorized: Bool = true,
                                                  query: [URLQueryItem] = [], headers: [String: String] = [:]) async throws -> Result {
        let data = try await perform(path, method: method, body: body, authorized: authorized, query: query, headers: headers)
        return try decoder.decode(Result.self, from: data)
    }

    func sendNoContent<Body: Encodable>(_ path: String, method: String, body: Body?, headers: [String: String] = [:]) async throws {
        _ = try await perform(path, method: method, body: body, authorized: true, query: [], headers: headers)
    }

    /// 只清本机令牌，不调后端（注销账户成功后令牌已经在服务端作废）。
    func clearTokens() { tokens.clear() }

    private func perform<Body: Encodable>(_ path: String, method: String, body: Body?, authorized: Bool,
                                          query: [URLQueryItem], headers: [String: String]) async throws -> Data {
        do {
            return try await raw(path, method: method, body: body, token: authorized ? tokens.read()?.accessToken : nil,
                                 authorized: authorized, query: query, headers: headers)
        } catch let error as CloudAPIError where authorized && error.statusCode == 401 {
            try await refreshTokens()
            return try await raw(path, method: method, body: body, token: tokens.read()?.accessToken,
                                 authorized: true, query: query, headers: headers)
        }
    }

    private func refreshTokens() async throws {
        guard let current = tokens.read() else { throw CloudAPIError(statusCode: 401, code: "not_logged_in") }
        struct Body: Encodable { let refreshToken: String }
        do {
            let data = try await raw("auth/refresh", method: "POST", body: Body(refreshToken: current.refreshToken), token: nil, authorized: false)
            tokens.write(try decoder.decode(AuthTokens.self, from: data))
        } catch {
            tokens.clear()
            throw CloudAPIError(statusCode: 401, code: "session_expired")
        }
    }

    private func raw<Body: Encodable>(_ path: String, method: String, body: Body?, token: String?, authorized: Bool,
                                      query: [URLQueryItem] = [], headers: [String: String] = [:]) async throws -> Data {
        if authorized && token == nil { throw CloudAPIError(statusCode: 401, code: "not_logged_in") }
        var url = baseURL.appendingPathComponent("api/v1/" + path)
        if !query.isEmpty, var components = URLComponents(url: url, resolvingAgainstBaseURL: false) {
            components.queryItems = query
            url = components.url ?? url
        }
        var request = URLRequest(url: url)
        request.httpMethod = method
        for (name, value) in headers { request.setValue(value, forHTTPHeaderField: name) }
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try encoder.encode(body)
        }
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        let (data, response) = try await transport.send(request)
        guard (200..<300).contains(response.statusCode) else {
            let code = (try? JSONSerialization.jsonObject(with: data) as? [String: Any])?["error"] as? String ?? "http_\(response.statusCode)"
            throw CloudAPIError(statusCode: response.statusCode, code: code)
        }
        return data
    }
}

public enum Endpoints {
    public static func translationSocketURL(for base: URL) -> URL {
        var components = URLComponents(url: base, resolvingAgainstBaseURL: false) ?? URLComponents()
        components.scheme = base.scheme == "https" ? "wss" : "ws"
        components.path = "/ws/translate"
        components.query = nil
        return components.url ?? base
    }
}
