import Combine
import Foundation

/// GET /api/v1/languages 的返回：`{"version": "...", "languages": [{"code": "zh"}, ...]}`。
/// `version` 后端现在给字符串，也接受数字，统一存成字符串。
public struct SupportedLanguageList: Codable, Equatable, Sendable {
    public var version: String
    public var codes: [String]

    public init(version: String, codes: [String]) {
        self.version = version
        self.codes = codes
    }

    private struct Entry: Codable { let code: String }
    private enum CodingKeys: String, CodingKey { case version, languages }

    public init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        if let text = try? container.decode(String.self, forKey: .version) {
            version = text
        } else {
            version = String(try container.decode(Int.self, forKey: .version))
        }
        codes = try container.decode([Entry].self, forKey: .languages).map(\.code)
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(version, forKey: .version)
        try container.encode(codes.map(Entry.init(code:)), forKey: .languages)
    }

    /// 内置兜底：只有中文、英语、法语、越南语。绝不退回到转盘上的 27 种全开。
    public static let builtIn = SupportedLanguageList(version: "builtin", codes: ["zh", "en", "fr", "vi"])
}

/// 可用语言的来源和缓存。进主界面、回到前台时取：
/// 成功就用后端的并缓存到 UserDefaults，之后不再取；失败用缓存（没有缓存用内置四种），下次再试。
@MainActor
public final class SupportedLanguagesStore: ObservableObject {
    public enum Source: Equatable, Sendable { case builtIn, cache, network, fixed }

    @Published public private(set) var list: SupportedLanguageList
    @Published public private(set) var source: Source

    public var enabledCodes: Set<String> { Set(list.codes) }
    public func isEnabled(_ code: String) -> Bool { list.codes.contains(code) }

    public static let cacheKey = "LTSupportedLanguages.v1"

    private let defaults: UserDefaults
    private let known: Set<String>?
    /// 已经成功取到过（或用的是固定名单），之后 `refreshOnce` 不再联网。
    private var hasFetched = false
    /// 正在取，防止同时发两次请求。
    private var fetching = false

    /// - Parameters:
    ///   - known: App 认识的语言代码（转盘上的 27 种）。不认识的代码会被丢掉；
    ///     剩下少于两种时整份名单视为无效。
    ///   - fixed: 截图 / 界面测试用的固定名单。给了就不读缓存、也不联网。
    public init(defaults: UserDefaults = .standard, known: Set<String>? = nil, fixed: SupportedLanguageList? = nil) {
        self.defaults = defaults
        self.known = known
        if let fixed, let clean = Self.sanitize(fixed, known: known) {
            list = clean
            source = .fixed
            hasFetched = true
        } else if let cached = Self.loadCache(defaults, known: known) {
            list = cached
            source = .cache
        } else {
            list = Self.sanitize(.builtIn, known: known) ?? .builtIn
            source = .builtIn
        }
    }

    /// 成功取到一次以后就不再取（同一个 store 再调直接返回）；正在取时再调也直接返回。
    /// 失败（包括名单无效）时保持缓存或内置名单，下次调用再试——
    /// 国区首次启动时联网授权弹窗还没点，第一次请求常常失败，不能就此停在内置四种直到重启。
    public func refreshOnce(_ fetch: @Sendable () async throws -> SupportedLanguageList) async {
        guard !hasFetched, !fetching else { return }
        fetching = true
        defer { fetching = false }
        if await refresh(fetch) { hasFetched = true }
    }

    /// 返回这次有没有拿到可用的名单。
    @discardableResult
    public func refresh(_ fetch: @Sendable () async throws -> SupportedLanguageList) async -> Bool {
        guard source != .fixed else { return false }
        do {
            let fetched = try await fetch()
            guard let clean = Self.sanitize(fetched, known: known) else { return false }
            list = clean
            source = .network
            if let data = try? JSONEncoder().encode(clean) {
                defaults.set(data, forKey: Self.cacheKey)
            }
            return true
        } catch {
            // 网络失败：保持当前（缓存或内置四种）。
            return false
        }
    }

    /// 小写、去重、去掉不认识的代码；少于两种视为无效（单语言没法翻译）。
    static func sanitize(_ list: SupportedLanguageList, known: Set<String>?) -> SupportedLanguageList? {
        var seen = Set<String>()
        var codes: [String] = []
        for raw in list.codes {
            let code = raw.trimmingCharacters(in: .whitespaces).lowercased()
            guard !code.isEmpty, code.count <= 8, !seen.contains(code) else { continue }
            if let known, !known.contains(code) { continue }
            seen.insert(code)
            codes.append(code)
        }
        guard codes.count >= 2 else { return nil }
        return SupportedLanguageList(version: list.version, codes: codes)
    }

    static func loadCache(_ defaults: UserDefaults, known: Set<String>?) -> SupportedLanguageList? {
        guard let data = defaults.data(forKey: cacheKey),
              let decoded = try? JSONDecoder().decode(SupportedLanguageList.self, from: data) else { return nil }
        return sanitize(decoded, known: known)
    }
}
