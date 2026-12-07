import Foundation

// 翻译记录（存档）。规则照师兄安卓端 `history/LocalHistoryRepository.kt`、`LocalHistorySaveController.kt`：
// - 一轮原文、译文都定稿才存，半句不存；
// - 本机先存，再推到云端（`history/sync/push`），然后拉云端变更（`history/sync/pull`）；
// - 本机删除永远优先（删掉的会话不会被旧的上传或拉取复活）；标题按 `title_updated_at` 新的为准；
// - 云端历史满了（409 history_limit_exceeded）就不再写新记录。
// 这里只放纯数据和合并规则，存盘和联网在 App 的 `HistoryStore`。

/// 一轮：一句原文和它的译文。
public struct HistoryTurnRecord: Codable, Equatable, Identifiable, Sendable {
    public var id: String
    public var sourceLanguage: String
    public var targetLanguage: String
    public var sourceText: String
    public var translatedText: String
    public var completedAt: Date

    public init(id: String = UUID().uuidString.lowercased(), sourceLanguage: String, targetLanguage: String,
                sourceText: String, translatedText: String, completedAt: Date) {
        self.id = id
        self.sourceLanguage = sourceLanguage
        self.targetLanguage = targetLanguage
        self.sourceText = sourceText
        self.translatedText = translatedText
        self.completedAt = completedAt
    }

    /// 上传的 payload：和安卓端同一格式的 JSON（snake_case，时间是毫秒）。
    private struct Payload: Codable {
        var sourceLanguage: String
        var targetLanguage: String
        var sourceText: String
        var translatedText: String
        var completedAtMillis: Int64
    }

    public func payload() -> Data {
        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        encoder.outputFormatting = [.sortedKeys]
        let body = Payload(sourceLanguage: sourceLanguage, targetLanguage: targetLanguage, sourceText: sourceText,
                           translatedText: translatedText, completedAtMillis: Int64((completedAt.timeIntervalSince1970 * 1000).rounded()))
        return (try? encoder.encode(body)) ?? Data()
    }

    public init?(id: String, payload: Data) {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        guard let body = try? decoder.decode(Payload.self, from: payload) else { return nil }
        self.init(id: id, sourceLanguage: body.sourceLanguage, targetLanguage: body.targetLanguage,
                  sourceText: body.sourceText, translatedText: body.translatedText,
                  completedAt: Date(timeIntervalSince1970: TimeInterval(body.completedAtMillis) / 1000))
    }
}

/// 一次会话（一次开始到结束）。
public struct HistorySessionRecord: Codable, Equatable, Identifiable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case faceToFace = "face_to_face"
        case solo
        /// 从云端拉下来、本机不知道是哪种。
        case synced
    }

    public var id: String
    public var kind: Kind
    public var createdAt: Date
    public var title: String?
    public var titleUpdatedAt: Date?
    public var turns: [HistoryTurnRecord]

    public init(id: String = UUID().uuidString.lowercased(), kind: Kind, createdAt: Date, title: String? = nil,
                titleUpdatedAt: Date? = nil, turns: [HistoryTurnRecord] = []) {
        self.id = id
        self.kind = kind
        self.createdAt = createdAt
        self.title = title
        self.titleUpdatedAt = titleUpdatedAt
        self.turns = turns
    }

    /// 没起标题时：面对面「面对面翻译」，其他「同传翻译」。
    public var displayTitle: String {
        if let title, !title.isEmpty { return title }
        return kind == .faceToFace ? "面对面翻译" : "同传翻译"
    }

    /// 出现过的语言对（按第一次出现的顺序，不重复），元素是 (源, 目标) 代码。
    public var languagePairs: [LanguagePair] {
        var seen: [LanguagePair] = []
        for turn in turns {
            let pair = LanguagePair(source: turn.sourceLanguage, target: turn.targetLanguage)
            if !seen.contains(pair) { seen.append(pair) }
        }
        return seen
    }

    public struct LanguagePair: Equatable, Sendable {
        public var source: String
        public var target: String
    }
}

public struct HistoryLibrary: Codable, Equatable, Sendable {
    /// 新的在前。
    public private(set) var sessions: [HistorySessionRecord] = []
    /// 还没推上去的操作，按发生顺序。
    public private(set) var outbox: [HistoryOperation] = []
    /// 本机删过的会话。云端再推来的同一会话一律不要。
    public private(set) var tombstones: Set<String> = []
    /// 云端拉取游标，原样存。
    public private(set) var cursor: Int64 = 0
    /// 云端历史满了：不再写新记录，直到删掉一些。
    public var quotaExceeded = false

    public init() {}

    public static let maxTitleLength = 80

    /// 标题校验，文案照安卓端。返回 nil 表示可以。
    public static func titleError(_ title: String) -> String? {
        let trimmed = title.trimmingCharacters(in: .whitespaces)
        if trimmed.isEmpty { return "标题不能为空" }
        if trimmed.contains(where: \.isNewline) { return "标题不能包含换行" }
        if trimmed.count > maxTitleLength { return "标题最多 \(maxTitleLength) 个字符" }
        return nil
    }

    public func session(_ id: String) -> HistorySessionRecord? {
        sessions.first { $0.id == id }
    }

    /// 记下一轮。会话第一次有定稿的一轮时才建（安卓端也是这样）。满了返回 false。
    @discardableResult
    public mutating func record(_ turn: HistoryTurnRecord, sessionId: String, kind: HistorySessionRecord.Kind, startedAt: Date) -> Bool {
        guard !quotaExceeded, !tombstones.contains(sessionId) else { return false }
        if let index = sessions.firstIndex(where: { $0.id == sessionId }) {
            if let existing = sessions[index].turns.firstIndex(where: { $0.id == turn.id }) {
                sessions[index].turns[existing] = turn
            } else {
                sessions[index].turns.append(turn)
            }
        } else {
            insert(HistorySessionRecord(id: sessionId, kind: kind, createdAt: startedAt, turns: [turn]))
        }
        outbox.append(.upsertTurn(sessionId: sessionId, turnId: turn.id, plaintext: turn.payload()))
        return true
    }

    public mutating func rename(_ sessionId: String, to title: String, at date: Date) {
        guard let index = sessions.firstIndex(where: { $0.id == sessionId }) else { return }
        let trimmed = title.trimmingCharacters(in: .whitespaces)
        sessions[index].title = trimmed
        sessions[index].titleUpdatedAt = date
        outbox.append(.patchTitle(sessionId: sessionId, title: trimmed))
    }

    public mutating func delete(_ sessionId: String) {
        sessions.removeAll { $0.id == sessionId }
        tombstones.insert(sessionId)
        // 这个会话还没推上去的内容不用再推了，只推删除。
        outbox.removeAll { $0.sessionId == sessionId }
        outbox.append(.deleteSession(sessionId: sessionId))
        // 删掉一些之后可以再试着写（真满不满由下次推送的结果决定）。
        quotaExceeded = false
    }

    public mutating func deleteAll() {
        for session in sessions { delete(session.id) }
    }

    /// 推送成功后，把推上去的这几条从队列里拿掉。
    public mutating func acknowledge(_ sent: [HistoryOperation]) {
        let ids = Set(sent.map(\.operationId))
        outbox.removeAll { ids.contains($0.operationId) }
    }

    /// 应用一页云端变更，再把游标挪到这一页的 `next_cursor`。
    public mutating func apply(_ page: HistoryPage) {
        for change in page.changes { apply(change) }
        cursor = page.nextCursor
    }

    private mutating func apply(_ change: HistoryChange) {
        let sessionId = change.session.id
        if change.session.deletedAt != nil {
            sessions.removeAll { $0.id == sessionId }
            tombstones.insert(sessionId)
            return
        }
        if tombstones.contains(sessionId) { return }
        if !sessions.contains(where: { $0.id == sessionId }) {
            insert(HistorySessionRecord(id: sessionId, kind: .synced, createdAt: change.session.createdAt))
        }
        guard let index = sessions.firstIndex(where: { $0.id == sessionId }) else { return }
        if let title = change.session.title, let updated = change.session.titleUpdatedAt,
           sessions[index].titleUpdatedAt.map({ updated > $0 }) ?? true {
            sessions[index].title = title
            sessions[index].titleUpdatedAt = updated
        }
        guard let turn = change.turn else { return }
        if turn.deletedAt != nil {
            sessions[index].turns.removeAll { $0.id == turn.id }
        } else if let plaintext = turn.plaintext, let record = HistoryTurnRecord(id: turn.id, payload: plaintext) {
            if let existing = sessions[index].turns.firstIndex(where: { $0.id == record.id }) {
                sessions[index].turns[existing] = record
            } else {
                sessions[index].turns.append(record)
                sessions[index].turns.sort { $0.completedAt < $1.completedAt }
            }
        }
    }

    private mutating func insert(_ session: HistorySessionRecord) {
        let index = sessions.firstIndex { $0.createdAt < session.createdAt } ?? sessions.endIndex
        sessions.insert(session, at: index)
    }

    /// 列表里显示的会话：有内容的，按搜索词过滤（标题、原文、译文、语言代码，忽略大小写）。
    public func visibleSessions(matching query: String = "") -> [HistorySessionRecord] {
        let withTurns = sessions.filter { !$0.turns.isEmpty }
        let needle = query.trimmingCharacters(in: .whitespaces)
        guard !needle.isEmpty else { return withTurns }
        return withTurns.filter { session in
            if session.displayTitle.localizedCaseInsensitiveContains(needle) { return true }
            return session.turns.contains { turn in
                turn.sourceText.localizedCaseInsensitiveContains(needle)
                    || turn.translatedText.localizedCaseInsensitiveContains(needle)
                    || turn.sourceLanguage.localizedCaseInsensitiveContains(needle)
                    || turn.targetLanguage.localizedCaseInsensitiveContains(needle)
            }
        }
    }
}
