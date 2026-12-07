import XCTest
@testable import LiveTransCore

/// 合并规则照安卓端 `LocalHistoryRepository`：本机删除优先、标题按更新时间、满了不再写。
final class HistoryLibraryTests: XCTestCase {
    private let t0 = Date(timeIntervalSince1970: 1_796_515_200)

    private func turn(_ id: String, _ text: String, at offset: TimeInterval = 0) -> HistoryTurnRecord {
        HistoryTurnRecord(id: id, sourceLanguage: "zh", targetLanguage: "en", sourceText: text, translatedText: "T:\(text)",
                          completedAt: t0.addingTimeInterval(offset))
    }

    private func page(_ json: String) throws -> HistoryPage {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        decoder.dateDecodingStrategy = .iso8601
        return try decoder.decode(HistoryPage.self, from: Data(json.utf8))
    }

    func testPayloadMatchesAndroidContract() throws {
        let record = turn("t", "你好")
        let object = try XCTUnwrap(JSONSerialization.jsonObject(with: record.payload()) as? [String: Any])
        XCTAssertEqual(Set(object.keys), ["source_language", "target_language", "source_text", "translated_text", "completed_at_millis"])
        XCTAssertEqual(object["completed_at_millis"] as? Int64, 1_796_515_200_000)
        XCTAssertEqual(HistoryTurnRecord(id: "t", payload: record.payload()), record)
    }

    func testRecordCreatesSessionOnFirstTurnAndQueuesUpload() {
        var library = HistoryLibrary()
        library.record(turn("t1", "一"), sessionId: "s", kind: .faceToFace, startedAt: t0)
        library.record(turn("t2", "二", at: 5), sessionId: "s", kind: .faceToFace, startedAt: t0)
        // 同一轮再定稿一次是覆盖，不是追加。
        library.record(turn("t2", "二改", at: 6), sessionId: "s", kind: .faceToFace, startedAt: t0)
        XCTAssertEqual(library.sessions.count, 1)
        XCTAssertEqual(library.sessions[0].turns.map(\.sourceText), ["一", "二改"])
        XCTAssertEqual(library.sessions[0].displayTitle, "面对面翻译")
        XCTAssertEqual(library.outbox.map(\.kind), [.turnUpsert, .turnUpsert, .turnUpsert])
    }

    func testNewestSessionFirst() {
        var library = HistoryLibrary()
        library.record(turn("a", "旧"), sessionId: "old", kind: .solo, startedAt: t0)
        library.record(turn("b", "新"), sessionId: "new", kind: .solo, startedAt: t0.addingTimeInterval(60))
        XCTAssertEqual(library.sessions.map(\.id), ["new", "old"])
        XCTAssertEqual(library.sessions[0].displayTitle, "同传翻译")
    }

    func testDeleteDropsPendingUploadsAndBlocksResurrection() throws {
        var library = HistoryLibrary()
        library.record(turn("t", "一"), sessionId: "s", kind: .solo, startedAt: t0)
        library.delete("s")
        XCTAssertTrue(library.sessions.isEmpty)
        XCTAssertEqual(library.outbox.map(\.kind), [.sessionDelete])
        // 云端还带着旧内容：不能复活，也不能再在本机记。
        let payload = turn("t", "一").payload().base64EncodedString()
        library.apply(try page(#"{"changes":[{"cursor":5,"session":{"id":"s","created_at":"2026-12-06T00:00:00Z"},"turn":{"id":"t","session_id":"s","created_at":"2026-12-06T00:00:00Z","payload":"\#(payload)"}}],"next_cursor":5,"has_more":false}"#))
        XCTAssertTrue(library.sessions.isEmpty)
        XCTAssertFalse(library.record(turn("t2", "二"), sessionId: "s", kind: .solo, startedAt: t0))
        XCTAssertEqual(library.cursor, 5)
    }

    func testPullAddsSyncedSessionAndRemoteDeleteRemovesIt() throws {
        var library = HistoryLibrary()
        let payload = turn("t", "云端").payload().base64EncodedString()
        library.apply(try page(#"{"changes":[{"cursor":1,"session":{"id":"r","created_at":"2026-12-06T00:00:00Z","title":"会议","title_updated_at":"2026-12-06T00:00:01Z"},"turn":{"id":"t","session_id":"r","created_at":"2026-12-06T00:00:00Z","payload":"\#(payload)"}}],"next_cursor":1,"has_more":false}"#))
        XCTAssertEqual(library.sessions.first?.kind, .synced)
        XCTAssertEqual(library.sessions.first?.displayTitle, "会议")
        XCTAssertEqual(library.sessions.first?.turns.first?.sourceText, "云端")
        library.apply(try page(#"{"changes":[{"cursor":2,"session":{"id":"r","created_at":"2026-12-06T00:00:00Z","deleted_at":"2026-12-06T01:00:00Z"}}],"next_cursor":2,"has_more":false}"#))
        XCTAssertTrue(library.sessions.isEmpty)
        XCTAssertTrue(library.tombstones.contains("r"))
    }

    func testOlderRemoteTitleDoesNotOverrideNewerLocalTitle() throws {
        var library = HistoryLibrary()
        library.record(turn("t", "一"), sessionId: "s", kind: .solo, startedAt: t0)
        library.rename("s", to: "本机标题", at: t0.addingTimeInterval(100))
        library.apply(try page(#"{"changes":[{"cursor":3,"session":{"id":"s","created_at":"2026-12-06T00:00:00Z","title":"旧标题","title_updated_at":"2026-12-06T00:00:50Z"}}],"next_cursor":3,"has_more":false}"#))
        XCTAssertEqual(library.session("s")?.title, "本机标题")
        library.apply(try page(#"{"changes":[{"cursor":4,"session":{"id":"s","created_at":"2026-12-06T00:00:00Z","title":"新标题","title_updated_at":"2026-12-06T00:10:00Z"}}],"next_cursor":4,"has_more":false}"#))
        XCTAssertEqual(library.session("s")?.title, "新标题")
    }

    func testQuotaExceededStopsRecordingUntilSomethingIsDeleted() {
        var library = HistoryLibrary()
        library.record(turn("t", "一"), sessionId: "s", kind: .solo, startedAt: t0)
        library.quotaExceeded = true
        XCTAssertFalse(library.record(turn("t2", "二"), sessionId: "s2", kind: .solo, startedAt: t0))
        library.delete("s")
        XCTAssertTrue(library.record(turn("t3", "三"), sessionId: "s3", kind: .solo, startedAt: t0))
    }

    func testAcknowledgeRemovesOnlySentOperations() {
        var library = HistoryLibrary()
        library.record(turn("t1", "一"), sessionId: "s", kind: .solo, startedAt: t0)
        let sent = library.outbox
        library.record(turn("t2", "二"), sessionId: "s", kind: .solo, startedAt: t0)
        library.acknowledge(sent)
        XCTAssertEqual(library.outbox.map(\.turnId), ["t2"])
    }

    func testTitleValidationMessages() {
        XCTAssertEqual(HistoryLibrary.titleError("  "), "标题不能为空")
        XCTAssertEqual(HistoryLibrary.titleError("a\nb"), "标题不能包含换行")
        XCTAssertEqual(HistoryLibrary.titleError(String(repeating: "字", count: 81)), "标题最多 80 个字符")
        XCTAssertNil(HistoryLibrary.titleError(String(repeating: "字", count: 80)))
    }

    func testSearchCoversTitleTextAndLanguage() {
        var library = HistoryLibrary()
        library.record(turn("t", "洗手间在哪"), sessionId: "s", kind: .faceToFace, startedAt: t0)
        XCTAssertEqual(library.visibleSessions(matching: "洗手间").count, 1)
        XCTAssertEqual(library.visibleSessions(matching: "t:洗手").count, 1)
        XCTAssertEqual(library.visibleSessions(matching: "EN").count, 1)
        XCTAssertEqual(library.visibleSessions(matching: "面对面").count, 1)
        XCTAssertTrue(library.visibleSessions(matching: "机场").isEmpty)
    }

    func testLibraryRoundTripsThroughJSON() throws {
        var library = HistoryLibrary()
        library.record(turn("t", "一"), sessionId: "s", kind: .solo, startedAt: t0)
        library.delete("other")
        let data = try JSONEncoder().encode(library)
        XCTAssertEqual(try JSONDecoder().decode(HistoryLibrary.self, from: data), library)
    }
}
