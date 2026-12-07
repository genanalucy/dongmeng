import Foundation
import LiveTransCore

/// 本机翻译记录 + 云端同步。数据和合并规则在 `HistoryLibrary`（LiveTransCore），这里管存盘和联网。
///
/// 存盘：Application Support 里一个 JSON 文件，用 iOS 数据保护加密（设备第一次解锁后可读，
/// 锁屏时后台录音也能写）。安卓端是自己用 Keystore 加密，iOS 用系统的文件保护做同样的事。
/// 云端：服务器没开历史（404）就只存本机，界面照常用。
@MainActor
final class HistoryStore: ObservableObject {
    enum SyncState: Equatable {
        case idle
        case syncing
        case synced
        /// 服务器没开云端历史（接口 404）。
        case unavailable
        case failed(String)
    }

    @Published private(set) var library: HistoryLibrary
    @Published private(set) var syncState: SyncState = .idle
    /// 有一轮没存进本机（写盘失败或云端满了）。翻译界面顶部提示「部分文字未能保存到本机」。
    @Published var saveFailed = false

    private let api: CloudAPIClient?
    private let fileURL: URL?
    private var syncTask: Task<Void, Never>?

    init(api: CloudAPIClient?, fileURL: URL? = HistoryStore.defaultFileURL) {
        self.api = api
        self.fileURL = fileURL
        library = fileURL.flatMap(Self.load) ?? HistoryLibrary()
    }

    /// 截图和预览用：内存里的示例记录，不存盘、不联网。
    static func preview() -> HistoryStore {
        let store = HistoryStore(api: nil, fileURL: nil)
        let base = Date(timeIntervalSince1970: 1_796_515_200)
        let lines: [(String, String)] = [
            ("您好，请问这批货什么时候到港？", "Hello, when will this shipment arrive at the port?"),
            ("这批货为什么延迟了？", "Why has this shipment been delayed?"),
            ("海关最近查得比较严。", "Customs inspections have been stricter recently."),
        ]
        let solo = "preview-solo"
        for (offset, line) in lines.enumerated() {
            store.library.record(HistoryTurnRecord(sourceLanguage: "zh", targetLanguage: "en", sourceText: line.0, translatedText: line.1,
                                                   completedAt: base.addingTimeInterval(-7_200 + Double(offset) * 20)),
                                 sessionId: solo, kind: .solo, startedAt: base.addingTimeInterval(-7_200))
        }
        let f2f = "preview-f2f"
        store.library.record(HistoryTurnRecord(sourceLanguage: "zh", targetLanguage: "fr", sourceText: "请问洗手间在哪里？",
                                               translatedText: "Où sont les toilettes, s'il vous plaît ?", completedAt: base.addingTimeInterval(-600)),
                             sessionId: f2f, kind: .faceToFace, startedAt: base.addingTimeInterval(-620))
        store.library.record(HistoryTurnRecord(sourceLanguage: "fr", targetLanguage: "zh", sourceText: "Au bout du couloir, à gauche.",
                                               translatedText: "走廊尽头左手边。", completedAt: base.addingTimeInterval(-590)),
                             sessionId: f2f, kind: .faceToFace, startedAt: base.addingTimeInterval(-620))
        store.library.rename(solo, to: "港口提货", at: base)
        return store
    }

    nonisolated static var defaultFileURL: URL? {
        guard let folder = try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                        appropriateFor: nil, create: true) else { return nil }
        return folder.appendingPathComponent("history.json")
    }

    // MARK: - 写

    /// 翻译会话里一轮定稿了。
    func record(_ turn: HistoryTurnRecord, sessionId: String, kind: HistorySessionRecord.Kind, startedAt: Date) {
        guard library.record(turn, sessionId: sessionId, kind: kind, startedAt: startedAt) else {
            saveFailed = true
            return
        }
        saveFailed = false
        persist()
        scheduleSync()
    }

    func rename(_ sessionId: String, to title: String) {
        library.rename(sessionId, to: title, at: Date())
        persist()
        scheduleSync()
    }

    func delete(_ sessionId: String) {
        library.delete(sessionId)
        persist()
        scheduleSync()
    }

    func deleteAll() {
        library.deleteAll()
        persist()
        scheduleSync()
    }

    /// 退出登录、注销账户：本机记录全部清掉（安卓端 `discardUser`），不往云端推删除。
    func discardLocal() {
        syncTask?.cancel()
        library = HistoryLibrary()
        syncState = .idle
        saveFailed = false
        if let fileURL { try? FileManager.default.removeItem(at: fileURL) }
    }

    // MARK: - 同步

    /// 先推再拉，拉到没有更多为止。打开历史页、写入新记录后各触发一次。
    func sync() async {
        guard let api, syncState != .syncing else { return }
        syncState = .syncing
        do {
            while !library.outbox.isEmpty {
                let batch = Array(library.outbox.prefix(100))
                do {
                    try await api.pushHistory(batch)
                } catch let error as CloudAPIError where error.code == "history_limit_exceeded" {
                    // 满了：这批里的新内容推不上去。标记满，不再写新记录；删除操作照常留着下次推。
                    library.quotaExceeded = true
                    persist()
                    throw error
                }
                library.acknowledge(batch)
                persist()
            }
            var page: HistoryPage
            repeat {
                page = try await api.pullHistory(after: library.cursor)
                library.apply(page)
                persist()
            } while page.hasMore
            syncState = .synced
        } catch let error as CloudAPIError where error.statusCode == 404 {
            syncState = .unavailable
        } catch let error as CloudAPIError where error.code == "history_limit_exceeded" {
            syncState = .failed("云端历史已满，请删除一些记录后再继续翻译")
        } catch {
            syncState = .failed(Self.syncMessage(error))
        }
    }

    private func scheduleSync() {
        guard api != nil else { return }
        syncTask?.cancel()
        syncTask = Task { [weak self] in
            // 连续几轮写入时合成一次推送。
            try? await Task.sleep(for: .seconds(2))
            guard !Task.isCancelled else { return }
            await self?.sync()
        }
    }

    static func syncMessage(_ error: Error) -> String {
        if (error as? URLError) != nil { return "网络不可用，可稍后重试" }
        if let error = error as? CloudAPIError, error.requiresLogin { return "登录状态已失效，请重新登录" }
        return "云端服务暂不可用，可稍后重试"
    }

    // MARK: - 存盘

    private static func load(from url: URL) -> HistoryLibrary? {
        guard let data = try? Data(contentsOf: url) else { return nil }
        return try? JSONDecoder().decode(HistoryLibrary.self, from: data)
    }

    private func persist() {
        guard let fileURL else { return }
        do {
            let data = try JSONEncoder().encode(library)
            try data.write(to: fileURL, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
        } catch {
            saveFailed = true
        }
    }
}

/// 导出成纯文本（分享用），格式照安卓端。
enum HistoryExport {
    static func text(_ session: HistorySessionRecord) -> String {
        var lines = [session.displayTitle,
                     "时间：\(AccountFormat.shortDate(session.createdAt))",
                     "记录数：\(session.turns.count)"]
        for (index, turn) in session.turns.enumerated() {
            lines.append("")
            lines.append("第\(index + 1)条 · \(HistoryFormat.language(turn.sourceLanguage)) → \(HistoryFormat.language(turn.targetLanguage))")
            lines.append("原文：\(turn.sourceText)")
            lines.append("译文：\(turn.translatedText)")
        }
        return lines.joined(separator: "\n")
    }

    static func text(_ sessions: [HistorySessionRecord]) -> String {
        sessions.map(text).joined(separator: "\n\n————\n\n")
    }
}

enum HistoryFormat {
    /// 语言代码 → 当前界面语言下的名字（转盘上的叫法）。认不出就原样显示。
    static func language(_ code: String) -> String {
        DialLanguage.all.first { $0.id == code }?.displayName ?? code
    }

    /// 「中文 → English、中文 → Français」；没有时「语言待识别」。
    static func pairs(_ session: HistorySessionRecord) -> String {
        let pairs = session.languagePairs
        guard !pairs.isEmpty else { return "语言待识别" }
        return pairs.map { "\(language($0.source)) → \(language($0.target))" }.joined(separator: "、")
    }
}
