import Foundation

// 历史同步接口（livetrans-backend：cloud-api/API.md「Encrypted history sync」、internal/http/history.go）。
// 服务器没开历史（HISTORY_ENABLED 没设）时这几个接口都是 404，App 当作「云端历史未开通」，只存本机。
// payload 是标准 base64 的明文（只在 TLS 里传），服务器落库前按用户加密。

/// 本机待上传队列里也存这个（`HistoryLibrary.outbox`），所以可编解码。
public struct HistoryOperation: Codable, Equatable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case turnUpsert = "turn.upsert"
        case sessionDelete = "session.delete"
        case titlePatch = "title.patch"
    }

    public var operationId: String
    public var kind: Kind
    public var sessionId: String
    public var turnId: String?
    /// 标准 base64；`session.delete` 不带。
    public var payload: String?

    public static func upsertTurn(sessionId: String, turnId: String, plaintext: Data, operationId: String = UUID().uuidString.lowercased()) -> Self {
        .init(operationId: operationId, kind: .turnUpsert, sessionId: sessionId, turnId: turnId, payload: plaintext.base64EncodedString())
    }

    public static func patchTitle(sessionId: String, title: String, operationId: String = UUID().uuidString.lowercased()) -> Self {
        .init(operationId: operationId, kind: .titlePatch, sessionId: sessionId, turnId: nil, payload: Data(title.utf8).base64EncodedString())
    }

    public static func deleteSession(sessionId: String, operationId: String = UUID().uuidString.lowercased()) -> Self {
        .init(operationId: operationId, kind: .sessionDelete, sessionId: sessionId, turnId: nil, payload: nil)
    }
}

/// GET /history/sync/pull 的一条变更。会话或这一轮有 `deletedAt` 就是删除（终态），本机跟着删。
public struct HistoryChange: Decodable, Equatable, Sendable {
    public struct Session: Decodable, Equatable, Sendable {
        public var id: String
        public var createdAt: Date
        public var deletedAt: Date?
        public var title: String?
        public var titleUpdatedAt: Date?
    }

    public struct Turn: Decodable, Equatable, Sendable {
        public var id: String
        public var sessionId: String
        public var createdAt: Date
        public var deletedAt: Date?
        /// 标准 base64 的明文。删除了的这一轮没有。
        public var payload: String?

        public var plaintext: Data? { payload.flatMap { Data(base64Encoded: $0) } }
    }

    public var cursor: Int64
    public var session: Session
    public var turn: Turn?
}

public struct HistoryPage: Decodable, Equatable, Sendable {
    public var changes: [HistoryChange]
    /// 原样存下，下次拉取带上。只有把这一页的变更全部应用完才能存。
    public var nextCursor: Int64
    public var hasMore: Bool
}

extension CloudAPIClient {
    /// 一次最多 100 条。operation_id 是幂等键，重试时用同一个。
    @discardableResult
    public func pushHistory(_ operations: [HistoryOperation]) async throws -> [Int64] {
        precondition(operations.count <= 100, "历史推送一次最多 100 条")
        struct Body: Encodable { let operations: [HistoryOperation] }
        struct Result: Decodable { let cursors: [Int64] }
        let result: Result = try await send("history/sync/push", method: "POST", body: Body(operations: operations))
        return result.cursors
    }

    public func pullHistory(after cursor: Int64) async throws -> HistoryPage {
        try await send("history/sync/pull", method: "GET", body: Optional<String>.none,
                       query: [URLQueryItem(name: "cursor", value: String(max(cursor, 0)))])
    }

    @discardableResult
    public func deleteHistorySession(_ sessionId: String, idempotencyKey: String = UUID().uuidString.lowercased()) async throws -> Int64 {
        struct Result: Decodable { let cursor: Int64 }
        let result: Result = try await send("history/sessions/\(sessionId)", method: "DELETE", body: Optional<String>.none,
                                            headers: ["Idempotency-Key": idempotencyKey])
        return result.cursor
    }

    @discardableResult
    public func renameHistorySession(_ sessionId: String, title: String, operationId: String = UUID().uuidString.lowercased()) async throws -> Int64 {
        struct Body: Encodable { let operationId: String; let title: String }
        struct Result: Decodable { let cursor: Int64 }
        let result: Result = try await send("history/sessions/\(sessionId)/title", method: "PATCH",
                                            body: Body(operationId: operationId, title: title))
        return result.cursor
    }
}
