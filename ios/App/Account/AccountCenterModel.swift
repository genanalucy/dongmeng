import Foundation
import LiveTransCore

/// 账户中心「我的」的数据。页面结构和文案照师兄安卓端（genanalucy/dongmeng 的 `ui/account/AccountCenterPages.kt`、
/// `AccountSecurityScreen.kt`、`AppAboutScreen.kt`、`AccountDeletionPolicy.kt`），接口是同一套 cloud-api：
/// `/users/me`、`/account/overview`、`/account/identity`、`/account/usage`、`/users/me/devices`、`DELETE /account`。
/// 外观先用系统原生列表，等设计稿出了再换。
@MainActor
final class AccountCenterModel: ObservableObject, Identifiable {
    enum Load<Value: Equatable>: Equatable {
        case idle
        case loading
        case loaded(Value)
        case failed(String)

        var value: Value? {
            if case .loaded(let value) = self { return value }
            return nil
        }
    }

    @Published private(set) var user: Load<CloudUser> = .idle
    @Published private(set) var overview: Load<AccountOverview> = .idle
    @Published private(set) var identity: Load<AccountIdentity> = .idle
    @Published private(set) var devices: Load<[CloudDevice]> = .idle
    @Published private(set) var usage: Load<[AccountUsageItem]> = .idle
    @Published private(set) var isDeleting = false

    let installId: String
    private let api: CloudAPIClient?

    /// `api` 为 nil 是预览访客 / 截图：直接给示例数据，不联网。
    init(api: CloudAPIClient?, installId: String) {
        self.api = api
        self.installId = installId
        if api == nil { fillPreview() }
    }

    var isPreview: Bool { api == nil }

    /// 首页：用户、权益卡。
    func refresh() async {
        guard let api else { return }
        if user.value == nil { user = .loading }
        if overview.value == nil { overview = .loading }
        user = await Self.capture { try await api.me() }
        overview = await Self.capture { try await api.accountOverview() }
    }

    func loadIdentity() async {
        guard let api else { return }
        if identity.value == nil { identity = .loading }
        identity = await Self.capture { try await api.accountIdentity() }
    }

    func loadDevices() async {
        guard let api else { return }
        if devices.value == nil { devices = .loading }
        devices = await Self.capture { try await api.devices() }
    }

    /// 安卓端「最近使用」取前 20 条。
    func loadUsage() async {
        guard let api else { return }
        if usage.value == nil { usage = .loading }
        usage = await Self.capture { try await api.accountUsage(limit: 20, offset: 0) }
    }

    /// 能不能自助注销：管理员不行；旧版账户（没有用户名）不行。返回 nil 表示可以，否则是原因。
    var deletionBlockedReason: String? {
        if user.value?.isAdmin == true { return "管理员账户不支持自助删除。" }
        if let identity = identity.value, identity.username.isEmpty { return "该账户尚未设置用户名，暂不支持自助删除。" }
        return nil
    }

    /// 注销账户用的用户名：以 `/account/identity` 为准（`/account/overview` 对旧版账户会给「旧版用户」占位）。
    var confirmationUsername: String? {
        if let identity = identity.value { return identity.username.isEmpty ? nil : identity.username }
        return nil
    }

    /// 注销账户。成功返回 nil，失败返回给用户看的原因（文案照安卓端 `AccountDeletionPolicy`）。
    func deleteAccount(confirming username: String) async -> String? {
        guard let api else { return "预览模式不能删除账户。" }
        isDeleting = true
        defer { isDeleting = false }
        do {
            try await api.deleteAccount(confirmingUsername: username)
            return nil
        } catch let error as CloudAPIError {
            switch error.statusCode {
            case 400: return "提交的用户名无效，请检查后重试。"
            case 403: return "管理员账户不支持自助删除。"
            case 409: return "输入的用户名与当前账户不一致，请检查后重试。"
            default: return AppModel.describe(error)
            }
        } catch {
            return AppModel.describe(error)
        }
    }

    private static func capture<Value>(_ work: () async throws -> Value) async -> Load<Value> {
        do { return .loaded(try await work()) } catch { return .failed(AppModel.describe(error)) }
    }

    private func fillPreview() {
        let now = Date(timeIntervalSince1970: 1_796_515_200) // 2026-12-06，截图里日期固定
        user = .loaded(CloudUser(id: "preview", username: "preview", role: "user"))
        overview = .loaded(AccountOverview(
            username: "preview",
            entitlement: .init(kind: "trial", startsAt: now.addingTimeInterval(-86_400), expiresAt: now.addingTimeInterval(2 * 86_400 + 3_600),
                               active: true, remainingSeconds: 2 * 86_400 + 3_600),
            usage: .init(audioSeconds: 4_920, sessionCount: 6, lastUsedAt: now.addingTimeInterval(-3_600))))
        identity = .loaded(AccountIdentity(username: "preview", email: "preview@example.com", maskedPhone: nil))
        devices = .loaded([
            CloudDevice(id: "d1", installId: installId, lastSeenAt: now.addingTimeInterval(-60), createdAt: now.addingTimeInterval(-5 * 86_400)),
            CloudDevice(id: "d2", installId: "7f3a9c21-android", lastSeenAt: now.addingTimeInterval(-2 * 86_400), createdAt: now.addingTimeInterval(-20 * 86_400)),
        ])
        usage = .loaded([
            AccountUsageItem(sessionId: "u1", startedAt: now.addingTimeInterval(-3_900), endedAt: now.addingTimeInterval(-3_600),
                             durationSeconds: 300, sourceLanguage: "zh", targetLanguage: "en"),
            AccountUsageItem(sessionId: "u2", startedAt: now.addingTimeInterval(-90_000), endedAt: now.addingTimeInterval(-89_100),
                             durationSeconds: 900, sourceLanguage: "zh", targetLanguage: "fr"),
        ])
    }
}

/// 账户中心几处共用的格式（照安卓端 `AccountPresentationPolicy`）。
enum AccountFormat {
    /// 权益类型：trial「试用」，subscription / subscribed / paid「订阅」，其他「权益」。
    static func kind(_ entitlement: AccountOverview.Entitlement) -> String {
        switch entitlement.kind {
        case "trial": return "试用"
        case "subscription", "subscribed", "paid": return "订阅"
        default: return "权益"
        }
    }

    static func status(_ entitlement: AccountOverview.Entitlement, now: Date = Date()) -> String {
        if entitlement.active { return "有效" }
        if let expires = entitlement.expiresAt, expires <= now { return "已过期" }
        return "状态未知"
    }

    /// 只按天显示：「N 天剩余」，不足一天「不足 1 天」。优先用 remaining_seconds，没有再按到期时间推。
    static func remaining(_ entitlement: AccountOverview.Entitlement, now: Date = Date()) -> String {
        var seconds = entitlement.remainingSeconds
        if seconds <= 0, let expires = entitlement.expiresAt { seconds = Int(expires.timeIntervalSince(now)) }
        let days = seconds / 86_400
        return days < 1 ? "不足 1 天" : "\(days) 天剩余"
    }

    /// 「X 小时 Y 分」。
    static func total(_ seconds: Int) -> String {
        let minutes = max(seconds, 0) / 60
        let hours = minutes / 60
        return hours > 0 ? "\(hours) 小时 \(minutes % 60) 分" : "\(minutes) 分"
    }

    static func duration(_ seconds: Int) -> String {
        let seconds = max(seconds, 0)
        if seconds < 60 { return "\(seconds) 秒" }
        return total(seconds)
    }

    static func language(_ code: String?) -> String {
        guard let code, !code.isEmpty else { return "—" }
        return DialLanguage.all.first { $0.id == code }?.displayName ?? code
    }

    /// 「yyyy年M月d日 HH:mm」。
    static func longDate(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "zh_CN")
        formatter.dateFormat = "yyyy年M月d日 HH:mm"
        return formatter.string(from: date)
    }

    /// 「yyyy-MM-dd HH:mm」。
    static func shortDate(_ date: Date) -> String {
        let formatter = DateFormatter()
        formatter.locale = Locale(identifier: "en_US_POSIX")
        formatter.dateFormat = "yyyy-MM-dd HH:mm"
        return formatter.string(from: date)
    }
}
