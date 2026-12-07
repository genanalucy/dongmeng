import Foundation
import LiveTransCore

extension SupportedLanguagesStore {
    /// App 里用的那一份。名单只决定哪些语言可选；转盘照样显示 27 种，没开通的画灰。
    @MainActor static let app = SupportedLanguagesStore(known: DialLanguage.knownCodes, fixed: launchOverride())

    /// 截图（`-LTScreen …`）固定用内置四种（中、英、法、越），不联网、不读缓存。
    /// DEBUG / 预览包可以用 `-LTSpeechLanguages zh,en,ja` 指定名单，`all` 表示 27 种全开——
    /// 只给界面测试验证转盘本身的字母和排序规则用，正式包里没有这段，也绝不会退回 27 种全开。
    @MainActor private static func launchOverride() -> SupportedLanguageList? {
        let args = ProcessInfo.processInfo.arguments
        #if DEBUG || PREVIEW_BYPASS
        if let index = args.firstIndex(of: "-LTSpeechLanguages"), index + 1 < args.count {
            let value = args[index + 1]
            let codes = value == "all" ? DialLanguage.all.map(\.id) : value.split(separator: ",").map(String.init)
            return SupportedLanguageList(version: "launch-arg", codes: codes)
        }
        #endif
        if LaunchScreen.name != nil { return .builtIn }
        return nil
    }
}
