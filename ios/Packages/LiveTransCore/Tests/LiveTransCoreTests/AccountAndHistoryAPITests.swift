import XCTest
@testable import LiveTransCore

private final class RecordingTransport: HTTPTransport, @unchecked Sendable {
    var responses: [(Int, String)]
    var requests: [URLRequest] = []
    init(_ responses: [(Int, String)]) { self.responses = responses }
    func send(_ request: URLRequest) async throws -> (Data, HTTPURLResponse) {
        requests.append(request)
        let (status, body) = responses.removeFirst()
        return (Data(body.utf8), HTTPURLResponse(url: request.url!, statusCode: status, httpVersion: nil, headerFields: nil)!)
    }
}

/// 字段名、路径、方法都对照 livetrans-backend 的 cloud-api（internal/http/business.go、history.go）。
final class AccountAPITests: XCTestCase {
    let base = URL(string: "https://api.example.com")!
    private func client(_ responses: [(Int, String)]) -> (CloudAPIClient, RecordingTransport, InMemoryTokenStore) {
        let store = InMemoryTokenStore(AuthTokens(accessToken: "a", refreshToken: "r"))
        let transport = RecordingTransport(responses)
        return (CloudAPIClient(baseURL: base, tokens: store, transport: transport), transport, store)
    }

    func testDevicesDecodes() async throws {
        let (api, transport, _) = client([(200, #"{"devices":[{"id":"d1","install_id":"i1","last_seen_at":"2026-12-01T08:00:00.123Z","created_at":"2026-11-01T08:00:00Z"}]}"#)])
        let devices = try await api.devices()
        XCTAssertEqual(devices.map(\.installId), ["i1"])
        XCTAssertEqual(transport.requests.first?.url?.path, "/api/v1/users/me/devices")
        XCTAssertEqual(transport.requests.first?.httpMethod, "GET")
    }

    func testOverviewWithActiveEntitlement() async throws {
        let (api, _, _) = client([(200, #"{"username":"ralph","entitlement":{"kind":"trial","starts_at":"2026-12-01T00:00:00Z","expires_at":"2026-12-04T00:00:00Z","active":true,"remaining_seconds":7200},"usage":{"audio_seconds":95,"session_count":3,"last_used_at":"2026-12-02T10:00:00Z"}}"#)])
        let overview = try await api.accountOverview()
        XCTAssertEqual(overview.username, "ralph")
        XCTAssertEqual(overview.entitlement.kind, "trial")
        XCTAssertTrue(overview.entitlement.active)
        XCTAssertEqual(overview.entitlement.remainingSeconds, 7200)
        XCTAssertEqual(overview.usage.sessionCount, 3)
        XCTAssertNotNil(overview.usage.lastUsedAt)
    }

    /// 没有权益时后端仍给 entitlement 对象：Go 零时间、kind 省略、active=false。
    func testOverviewWithoutEntitlement() async throws {
        let (api, _, _) = client([(200, #"{"username":"ralph","entitlement":{"starts_at":"0001-01-01T00:00:00Z","expires_at":"0001-01-01T00:00:00Z","active":false,"remaining_seconds":0},"usage":{"audio_seconds":0,"session_count":0,"last_used_at":null}}"#)])
        let overview = try await api.accountOverview()
        XCTAssertNil(overview.entitlement.kind)
        XCTAssertNil(overview.entitlement.expiresAt)
        XCTAssertFalse(overview.entitlement.active)
        XCTAssertNil(overview.usage.lastUsedAt)
    }

    func testUsageSendsBothPagingParameters() async throws {
        let (api, transport, _) = client([(200, #"{"usage":[{"session_id":"s1","started_at":"2026-12-01T08:00:00Z","ended_at":"2026-12-01T08:05:00Z","duration_seconds":300,"source_language":"zh","target_language":"en"}]}"#)])
        let items = try await api.accountUsage(limit: 80, offset: -3)
        XCTAssertEqual(items.first?.durationSeconds, 300)
        let components = URLComponents(url: try XCTUnwrap(transport.requests.first?.url), resolvingAgainstBaseURL: false)
        XCTAssertEqual(components?.path, "/api/v1/account/usage")
        XCTAssertEqual(components?.queryItems, [URLQueryItem(name: "limit", value: "50"), URLQueryItem(name: "offset", value: "0")])
    }

    func testUsageNullListIsEmpty() async throws {
        let (api, _, _) = client([(200, #"{"usage":null}"#)])
        let items = try await api.accountUsage()
        XCTAssertEqual(items, [])
    }

    func testIdentityDecodes() async throws {
        let (api, _, _) = client([(200, #"{"username":"ralph","email":"r@example.com","masked_phone":"138****0000"}"#)])
        let identity = try await api.accountIdentity()
        XCTAssertEqual(identity, AccountIdentity(username: "ralph", email: "r@example.com", maskedPhone: "138****0000"))
    }

    func testDeleteAccountSendsUsernameAndClearsTokens() async throws {
        let (api, transport, store) = client([(204, "")])
        try await api.deleteAccount(confirmingUsername: "ralph")
        let request = try XCTUnwrap(transport.requests.first)
        XCTAssertEqual(request.httpMethod, "DELETE")
        XCTAssertEqual(request.url?.path, "/api/v1/account")
        XCTAssertEqual(try JSONSerialization.jsonObject(with: XCTUnwrap(request.httpBody)) as? [String: String], ["username": "ralph"])
        XCTAssertNil(store.read())
    }

    func testDeleteAccountWrongUsernameKeepsTokens() async {
        let (api, _, store) = client([(409, #"{"error":"conflict"}"#)])
        do {
            try await api.deleteAccount(confirmingUsername: "someone")
            XCTFail("expected conflict")
        } catch let error as CloudAPIError {
            XCTAssertEqual(error.code, "conflict")
            XCTAssertNotNil(store.read())
        } catch { XCTFail("\(error)") }
    }
}

final class HistoryAPITests: XCTestCase {
    let base = URL(string: "https://api.example.com")!

    func testPushEncodesSnakeCaseAndOmitsMissingFields() async throws {
        let transport = RecordingTransport([(200, #"{"cursors":[7,8]}"#)])
        let api = CloudAPIClient(baseURL: base, tokens: InMemoryTokenStore(AuthTokens(accessToken: "a", refreshToken: "r")), transport: transport)
        let cursors = try await api.pushHistory([
            .upsertTurn(sessionId: "s", turnId: "t", plaintext: Data("你好".utf8), operationId: "o1"),
            .deleteSession(sessionId: "s", operationId: "o2"),
        ])
        XCTAssertEqual(cursors, [7, 8])
        let body = try JSONSerialization.jsonObject(with: XCTUnwrap(transport.requests.first?.httpBody)) as? [String: Any]
        let operations = try XCTUnwrap(body?["operations"] as? [[String: String]])
        XCTAssertEqual(operations[0], ["operation_id": "o1", "kind": "turn.upsert", "session_id": "s", "turn_id": "t", "payload": Data("你好".utf8).base64EncodedString()])
        XCTAssertEqual(operations[1], ["operation_id": "o2", "kind": "session.delete", "session_id": "s"])
    }

    func testPullDecodesChangesAndTombstones() async throws {
        let payload = Data(#"{"a":1}"#.utf8).base64EncodedString()
        let json = """
        {"changes":[
          {"cursor":3,"session":{"id":"s","created_at":"2026-12-01T00:00:00Z","deleted_at":null,"title":"会议","title_updated_at":"2026-12-01T00:00:01Z"},
           "turn":{"id":"t","session_id":"s","created_at":"2026-12-01T00:00:02Z","deleted_at":null,"payload":"\(payload)"}},
          {"cursor":4,"session":{"id":"s2","created_at":"2026-12-01T00:00:00Z","deleted_at":"2026-12-02T00:00:00Z"}}
        ],"next_cursor":4,"has_more":false}
        """
        let transport = RecordingTransport([(200, json)])
        let api = CloudAPIClient(baseURL: base, tokens: InMemoryTokenStore(AuthTokens(accessToken: "a", refreshToken: "r")), transport: transport)
        let page = try await api.pullHistory(after: 2)
        XCTAssertEqual(page.nextCursor, 4)
        XCTAssertFalse(page.hasMore)
        XCTAssertEqual(page.changes[0].session.title, "会议")
        XCTAssertEqual(page.changes[0].turn?.plaintext, Data(#"{"a":1}"#.utf8))
        XCTAssertNotNil(page.changes[1].session.deletedAt)
        XCTAssertNil(page.changes[1].turn)
        XCTAssertEqual(URLComponents(url: try XCTUnwrap(transport.requests.first?.url), resolvingAgainstBaseURL: false)?.queryItems,
                       [URLQueryItem(name: "cursor", value: "2")])
    }

    func testDeleteSessionSendsIdempotencyKey() async throws {
        let transport = RecordingTransport([(200, #"{"cursor":9}"#)])
        let api = CloudAPIClient(baseURL: base, tokens: InMemoryTokenStore(AuthTokens(accessToken: "a", refreshToken: "r")), transport: transport)
        let cursor = try await api.deleteHistorySession("s", idempotencyKey: "k")
        XCTAssertEqual(cursor, 9)
        XCTAssertEqual(transport.requests.first?.httpMethod, "DELETE")
        XCTAssertEqual(transport.requests.first?.url?.path, "/api/v1/history/sessions/s")
        XCTAssertEqual(transport.requests.first?.value(forHTTPHeaderField: "Idempotency-Key"), "k")
    }

    /// 服务器没开历史时是 404：调用方据此当作「云端历史未开通」。
    func testHistoryDisabledSurfaces404() async {
        let transport = RecordingTransport([(404, #"{"error":"not_found"}"#)])
        let api = CloudAPIClient(baseURL: base, tokens: InMemoryTokenStore(AuthTokens(accessToken: "a", refreshToken: "r")), transport: transport)
        do {
            _ = try await api.pullHistory(after: 0)
            XCTFail("expected 404")
        } catch let error as CloudAPIError {
            XCTAssertEqual(error.statusCode, 404)
        } catch { XCTFail("\(error)") }
    }
}
