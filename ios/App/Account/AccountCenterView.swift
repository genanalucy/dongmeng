import SwiftUI
import LiveTransCore

/// 「我的」（菜单键进入）。页面层级、文案照师兄安卓端账户中心：
/// 页头（用户名、身份）→ 权益卡 → 历史记录 / 权益详情 / 账户设置 / 安全与登录 / 关于。
/// 退出登录在「安全与登录」里，删除账户在「账户设置」里。全部用系统原生控件，外观以后按设计稿换。
///
/// 和安卓端不同的地方：
/// - 没有「兑换权益码」。App Store 审核指南 3.1.1 不允许用 App 外的兑换码解锁数字权益（待 Ralph 确认）。
/// - 没有「外观」和「检查更新」：iOS 版只有深色，更新走 App Store。
struct AccountCenterView: View {
    @StateObject private var model: AccountCenterModel
    @ObservedObject var history: HistoryStore
    @Environment(\.dismiss) private var dismiss

    init(model: AccountCenterModel, history: HistoryStore) {
        _model = StateObject(wrappedValue: model)
        self.history = history
    }

    var body: some View {
        NavigationStack {
            List {
                Section { header }
                Section {
                    NavigationLink {
                        EntitlementDetailPage(model: model)
                    } label: {
                        EntitlementCard(load: model.overview)
                    }
                    .accessibilityIdentifier("account.entitlementCard")
                }
                Section {
                    entry("历史记录", "查看本机保存的翻译记录", systemImage: "clock.arrow.circlepath", id: "account.history") {
                        HistoryView(store: history)
                    }
                    entry("权益详情", "权益状态与使用情况", systemImage: "rosette", id: "account.entitlement") {
                        EntitlementDetailPage(model: model)
                    }
                    entry("账户设置", "查看账户状态或删除账户", systemImage: "person.crop.circle", id: "account.settings") {
                        AccountSettingsPage(model: model, onDeleted: { dismiss() })
                    }
                    entry("安全与登录", "管理登录状态与安全选项", systemImage: "lock.shield", id: "account.security") {
                        AccountSecurityPage(model: model, onLoggedOut: { dismiss() })
                    }
                    entry("关于", "版本信息", systemImage: "info.circle", id: "account.about") {
                        AppAboutPage()
                    }
                }
            }
            .navigationTitle("我的")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { dismiss() }
                }
            }
            .refreshable { await model.refresh() }
            .task { await model.refresh() }
        }
    }

    @ViewBuilder private var header: some View {
        HStack(spacing: 14) {
            FigmaIcon.logo
                .frame(width: 36, height: 32)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                switch model.user {
                case .loaded(let user):
                    Text(model.overview.value?.username ?? user.username)
                        .font(.title3.weight(.semibold))
                        .accessibilityIdentifier("account.username")
                    Text(user.isAdmin ? "管理员账户" : "正式用户")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                case .failed:
                    Text("账户信息加载失败").font(.headline)
                default:
                    Text("正在加载账户信息").font(.headline).foregroundStyle(.secondary)
                }
            }
        }
        .padding(.vertical, 4)
    }

    private func entry<Destination: View>(_ title: String, _ subtitle: String, systemImage: String, id: String,
                                          @ViewBuilder destination: @escaping () -> Destination) -> some View {
        NavigationLink {
            destination()
        } label: {
            Label {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                    Text(subtitle).font(.footnote).foregroundStyle(.secondary)
                }
            } icon: {
                Image(systemName: systemImage)
            }
        }
        .accessibilityIdentifier(id)
    }
}

// MARK: - 权益卡

/// 左上类型、右上状态，中间「N 天剩余」，底下「到期 …」。没有权益、加载失败各有一套文案。
struct EntitlementCard: View {
    let load: AccountCenterModel.Load<AccountOverview>

    var body: some View {
        switch load {
        case .loaded(let overview) where overview.entitlement.active || overview.entitlement.expiresAt != nil:
            let entitlement = overview.entitlement
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Text(AccountFormat.kind(entitlement)).font(.subheadline.weight(.semibold))
                    Spacer()
                    Text(AccountFormat.status(entitlement))
                        .font(.subheadline)
                        .foregroundStyle(entitlement.active ? LT.Color.success : .secondary)
                }
                Text(entitlement.active ? AccountFormat.remaining(entitlement) : "已过期")
                    .font(.largeTitle.weight(.bold))
                    .accessibilityIdentifier("account.remaining")
                if let expires = entitlement.expiresAt {
                    Text("到期 \(AccountFormat.longDate(expires))")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.vertical, 6)
        case .loaded:
            VStack(alignment: .leading, spacing: 6) {
                Text("暂无有效权益").font(.headline)
                Text("开通后即可使用云端翻译。").font(.subheadline).foregroundStyle(.secondary)
            }
            .padding(.vertical, 6)
        case .failed:
            VStack(alignment: .leading, spacing: 6) {
                Text("权益状态暂不可确认").font(.headline)
                Text("网络或服务暂时不可用，请稍后重试。").font(.subheadline).foregroundStyle(.secondary)
            }
            .padding(.vertical, 6)
        case .idle, .loading:
            ProgressView().frame(maxWidth: .infinity, minHeight: 80)
        }
    }
}

// MARK: - 权益详情

struct EntitlementDetailPage: View {
    @ObservedObject var model: AccountCenterModel

    var body: some View {
        List {
            Section { EntitlementCard(load: model.overview) }
            if let usage = model.overview.value?.usage {
                Section("使用情况") {
                    Text(summary(usage))
                        .accessibilityIdentifier("account.usageSummary")
                }
            }
            Section("最近使用") {
                switch model.usage {
                case .loaded(let items) where items.isEmpty:
                    Text("还没有使用记录").foregroundStyle(.secondary)
                case .loaded(let items):
                    ForEach(items) { item in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(AccountFormat.shortDate(item.startedAt))
                            Text("\(AccountFormat.duration(item.durationSeconds)) · \(AccountFormat.language(item.sourceLanguage)) → \(AccountFormat.language(item.targetLanguage))")
                                .font(.footnote)
                                .foregroundStyle(.secondary)
                        }
                    }
                case .failed(let message):
                    Text(message).foregroundStyle(.secondary)
                case .idle, .loading:
                    ProgressView()
                }
            }
        }
        .navigationTitle("权益详情")
        .navigationBarTitleDisplayMode(.inline)
        .task { await model.loadUsage() }
        .refreshable {
            await model.refresh()
            await model.loadUsage()
        }
    }

    /// 「累计 X 小时 Y 分 · N 次会话 · 最近 {时间}」。
    private func summary(_ usage: AccountOverview.Usage) -> String {
        var parts = ["累计 \(AccountFormat.total(usage.audioSeconds))", "\(usage.sessionCount) 次会话"]
        if let last = usage.lastUsedAt { parts.append("最近 \(AccountFormat.shortDate(last))") }
        return parts.joined(separator: " · ")
    }
}

// MARK: - 账户设置（资料只读 + 删除账户）

struct AccountSettingsPage: View {
    @EnvironmentObject private var app: AppModel
    @ObservedObject var model: AccountCenterModel
    var onDeleted: () -> Void
    @State private var confirming = false
    @State private var typed = ""
    @State private var error: String?

    var body: some View {
        List {
            Section("账户资料") {
                switch model.identity {
                case .loaded(let identity):
                    LabeledContent("用户名", value: identity.username.isEmpty ? "未设置" : identity.username)
                    LabeledContent("邮箱", value: identity.email.isEmpty ? "未设置" : identity.email)
                    LabeledContent("手机号", value: identity.maskedPhone ?? "未绑定")
                case .failed(let message):
                    Text(message).foregroundStyle(.secondary)
                case .idle, .loading:
                    ProgressView()
                }
            }
            // 管理员看不到删除。
            if model.user.value?.isAdmin != true {
                Section {
                    if let reason = model.deletionBlockedReason {
                        Text(reason).foregroundStyle(.secondary)
                    } else {
                        Button("删除账户", role: .destructive) {
                            typed = ""
                            confirming = true
                        }
                        .disabled(model.confirmationUsername == nil || model.isDeleting)
                        .accessibilityIdentifier("account.delete")
                    }
                } header: {
                    Text("危险操作")
                } footer: {
                    if let error {
                        Text(error).foregroundStyle(LT.Color.danger)
                    } else {
                        Text("删除后将撤销登录状态和账户数据，且无法恢复。")
                    }
                }
            }
        }
        .navigationTitle("账户")
        .navigationBarTitleDisplayMode(.inline)
        .task { await model.loadIdentity() }
        .alert("确认删除账户", isPresented: $confirming) {
            TextField("用户名", text: $typed)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button(model.isDeleting ? "正在删除…" : "永久删除", role: .destructive) { Task { await submit() } }
                .disabled(typed != model.confirmationUsername)
            Button("取消", role: .cancel) {}
        } message: {
            Text("此操作不可恢复。请输入用户名“\(model.confirmationUsername ?? "")”以确认。")
        }
    }

    private func submit() async {
        // 逐字符一致才提交（安卓端同样不做大小写、空格折叠）。
        guard typed == model.confirmationUsername else { return }
        error = nil
        if let failure = await model.deleteAccount(confirming: typed) {
            error = failure
            return
        }
        onDeleted()
        await app.didDeleteAccount()
    }
}

// MARK: - 安全与登录（登录状态、退出登录、关联设备）

struct AccountSecurityPage: View {
    @EnvironmentObject private var app: AppModel
    @ObservedObject var model: AccountCenterModel
    var onLoggedOut: () -> Void
    @State private var confirmLogout = false

    var body: some View {
        List {
            Section("登录状态") {
                Text("已登录：\(model.overview.value?.username ?? model.user.value?.username ?? "—")")
                Text("登录令牌只保存在本机钥匙串里。")
                    .font(.footnote)
                    .foregroundStyle(.secondary)
                Button("退出登录", role: .destructive) { confirmLogout = true }
                    .accessibilityIdentifier("account.logout")
            }
            Section {
                switch model.devices {
                case .loaded(let devices) where devices.isEmpty:
                    Text("当前没有关联设备记录。登录并在设备上开始翻译后，设备会出现在这里。")
                        .foregroundStyle(.secondary)
                case .loaded(let devices):
                    ForEach(devices.sorted { $0.lastSeenAt > $1.lastSeenAt }) { device in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(device.installId == model.installId ? "本机" : "其他设备")
                            Text("设备标识 \(String(device.installId.prefix(8)))… · 最近活跃 \(AccountFormat.shortDate(device.lastSeenAt))")
                                .font(.footnote)
                                .foregroundStyle(.secondary)
                        }
                        .accessibilityIdentifier("account.device")
                    }
                case .failed:
                    Text("安全信息暂时无法更新，请稍后重试。").foregroundStyle(.secondary)
                case .idle, .loading:
                    ProgressView()
                }
            } header: {
                HStack {
                    Text("关联设备")
                    Spacer()
                    Button("刷新") { Task { await model.loadDevices() } }
                        .font(.footnote)
                        .textCase(nil)
                }
            } footer: {
                Text("以下设备曾在本账户下使用云翻译，按最近活跃排序。当前版本不支持远程移除其他设备的关联记录。")
            }
        }
        .navigationTitle("账户与安全")
        .navigationBarTitleDisplayMode(.inline)
        .task { await model.loadDevices() }
        .refreshable { await model.loadDevices() }
        .alert("确认退出登录", isPresented: $confirmLogout) {
            Button("退出登录", role: .destructive) {
                onLoggedOut()
                Task { await app.logout() }
            }
            Button("取消", role: .cancel) {}
        } message: {
            Text("退出后将撤销本机登录令牌并清除本地数据，需要重新登录才能继续使用云翻译。")
        }
    }
}

// MARK: - 关于

struct AppAboutPage: View {
    private var version: String {
        let info = Bundle.main.infoDictionary
        let short = info?["CFBundleShortVersionString"] as? String ?? "—"
        let build = info?["CFBundleVersion"] as? String ?? "—"
        return "\(short)（\(build)）"
    }

    var body: some View {
        List {
            Section {
                VStack(alignment: .leading, spacing: 4) {
                    Text("LiveTrans").font(.headline)
                    Text("版本 \(version)").foregroundStyle(.secondary)
                        .accessibilityIdentifier("about.version")
                }
            } footer: {
                // 隐私政策、用户协议网址上架前必须有，待确认。
                Text("更新通过 App Store 进行。")
            }
        }
        .navigationTitle("关于")
        .navigationBarTitleDisplayMode(.inline)
    }
}
