import SwiftUI
import LiveTransCore

@main
struct LiveTransApp: App {
    @StateObject private var app = AppModel()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(app)
                .preferredColorScheme(.dark)
        }
    }
}

/// CI 截图用的启动参数。`-LTScreen welcome|email|main|main-dial|main-f2f|main-f2f-dial|main-key-recording|main-key-dim|main-f2f-key-recording|plans`，
/// 以及置灰态 `main-dial-disabled|main-f2f-dial-disabled`（目标语言停在法语，两边邻居多是没开通的灰色），
/// 和状态胶囊 `main-capsule-recording|main-capsule-paused|main-capsule-translating`（空闲主屏右上角固定一枚胶囊，
/// 计时取 Figma 的 03:12 / 12:48 / 05:21，不开会话）。
/// 截图模式的可用语言固定为内置四种（中、英、法、越），不联网。
/// 师兄安卓端结构的原生界面（DECISIONS 2026-12-06）：`account`（我的）、`account-security`、`account-settings`、
/// `history`（历史列表）、`f2f-conversation`（面对面对话视图）、`f2f-split`（面对面视图）。都用示例数据，不联网。
enum LaunchScreen {
    static var name: String? {
        let args = ProcessInfo.processInfo.arguments
        guard let index = args.firstIndex(of: "-LTScreen"), index + 1 < args.count else { return nil }
        return args[index + 1]
    }
}

/// 根路由。CI 截图时用启动参数 `-LTScreen` 直接打开某一屏。
struct RootView: View {
    @EnvironmentObject private var app: AppModel
    @State private var showEmail = false
    /// 截图用的空闲会话，避免每次刷新 body 都新建控制器。
    @StateObject private var screenshotTranslator = TranslationController(api: nil, installId: "preview")

    private var forcedScreen: String? { LaunchScreen.name }
    private static let french = DialLanguage.all.first { $0.id == "fr" }

    var body: some View {
        Group {
            switch forcedScreen {
            case "welcome": WelcomeView()
            case "email": EmailLoginView()
            case "main": MainView(translator: screenshotTranslator)
            case "main-dial": MainView(translator: screenshotTranslator, opensDial: true)
            case "main-f2f": MainView(translator: screenshotTranslator, faceToFace: true)
            case "main-f2f-dial": MainView(translator: screenshotTranslator, opensDial: true, faceToFace: true)
            case "main-dial-disabled":
                MainView(translator: screenshotTranslator, opensDial: true, initialTarget: Self.french)
            case "main-f2f-dial-disabled":
                MainView(translator: screenshotTranslator, opensDial: true, faceToFace: true, initialTarget: Self.french)
            case "main-capsule-recording": MainView(translator: screenshotTranslator, capsulePreview: .recording)
            case "main-capsule-paused": MainView(translator: screenshotTranslator, capsulePreview: .paused)
            case "main-capsule-translating": MainView(translator: screenshotTranslator, capsulePreview: .translating)
            // 底栏录音键固定在录音中（20:3959），光环冻结在 t=0（100%）或 t=1.6（15%）。
            case "main-key-recording": MainView(translator: screenshotTranslator, keyPreview: .full)
            case "main-key-dim": MainView(translator: screenshotTranslator, keyPreview: .dim)
            case "main-f2f-key-recording": MainView(translator: screenshotTranslator, faceToFace: true, keyPreview: .full)
            case "account": AccountCenterView(model: app.makeAccountCenter(), history: app.history)
            case "account-security": NavigationStack { AccountSecurityPage(model: app.makeAccountCenter(), onLoggedOut: {}) }
            case "account-settings": NavigationStack { AccountSettingsPage(model: app.makeAccountCenter(), onDeleted: {}) }
            case "history": HistorySheet(store: app.history)
            case "f2f-conversation": ConversationScreenshot(layout: .conversation)
            case "f2f-split": ConversationScreenshot(layout: .split)
            default:
                if app.isLoggedIn {
                    MainView(translator: app.translator)
                } else if showEmail {
                    EmailLoginView(onBack: { showEmail = false })
                } else {
                    WelcomeView(onEmail: { showEmail = true })
                }
            }
        }
        // 登录后取价格和当前订阅，并开始监听续订等外部交易。
        .task(id: app.isLoggedIn) {
            #if DEBUG || PREVIEW_BYPASS
            if app.previewGuest != nil { return }
            #endif
            if app.isLoggedIn && forcedScreen == nil { await app.subscriptions.start() }
        }
        .animation(.spring(response: 0.45, dampingFraction: 0.9), value: app.isLoggedIn)
        .animation(.spring(response: 0.45, dampingFraction: 0.9), value: showEmail)
    }
}

/// 面对面对话界面的截图：两边各说了几句的示例，不开会话。
private struct ConversationScreenshot: View {
    let layout: FaceToFaceConversationView.Layout
    @StateObject private var translator = TranslationController.conversationPreview()

    var body: some View {
        FaceToFaceConversationView(translator: translator, near: .chinese, far: .english,
                                   initialLayout: layout, onStart: { _ in }, onClose: {})
    }
}
