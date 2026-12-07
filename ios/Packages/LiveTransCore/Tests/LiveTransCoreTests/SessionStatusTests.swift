import XCTest
@testable import LiveTransCore

final class SessionStatusTests: XCTestCase {
    private let t0 = Date(timeIntervalSince1970: 1_000_000)

    func testIdleShowsNoCapsule() {
        let status = SessionStatus()
        XCTAssertFalse(status.isActive)
        XCTAssertNil(status.capsule)
        XCTAssertEqual(status.elapsedText(at: t0), "00:00")
    }

    func testNewSessionStartsTranslatingNotRecording() {
        var status = SessionStatus()
        status.begin(at: t0)
        XCTAssertTrue(status.isActive)
        XCTAssertEqual(status.capsule, .translating)
        XCTAssertFalse(status.isRecording)
        XCTAssertFalse(status.isPaused)
    }

    func testRecordingToggle() {
        var status = SessionStatus()
        status.begin(at: t0)
        XCTAssertTrue(status.setRecording(true))
        XCTAssertEqual(status.capsule, .recording)
        XCTAssertFalse(status.setRecording(true), "重复开始录音不算变化")
        XCTAssertTrue(status.setRecording(false))
        XCTAssertEqual(status.capsule, .translating)
    }

    func testPauseWinsOverRecordingAndResumeRestores() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.setRecording(true)
        XCTAssertTrue(status.pause())
        XCTAssertEqual(status.capsule, .paused)
        XCTAssertTrue(status.isRecording, "暂停不清掉录音标记")
        XCTAssertFalse(status.pause())
        XCTAssertTrue(status.resume())
        XCTAssertEqual(status.capsule, .recording)
        XCTAssertFalse(status.resume())
    }

    func testPausedTranslatingResumesToTranslating() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause()
        status.resume()
        XCTAssertEqual(status.capsule, .translating)
    }

    func testNothingChangesWithoutSession() {
        var status = SessionStatus()
        XCTAssertFalse(status.setRecording(true))
        XCTAssertFalse(status.pause())
        XCTAssertFalse(status.resume())
        XCTAssertEqual(status, SessionStatus())
    }

    func testEndResetsEverything() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.setRecording(true)
        status.pause()
        status.end()
        XCTAssertEqual(status, SessionStatus())
        XCTAssertNil(status.capsule)
    }

    func testBeginAgainClearsPreviousFlags() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.setRecording(true)
        status.pause()
        status.begin(at: t0.addingTimeInterval(60))
        XCTAssertEqual(status.capsule, .translating)
        XCTAssertEqual(status.elapsedSeconds(at: t0.addingTimeInterval(65)), 5)
    }

    func testTimerIsTotalWallTimeIncludingPause() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause()
        XCTAssertEqual(status.elapsedText(at: t0.addingTimeInterval(768)), "12:48")
        status.resume()
        XCTAssertEqual(status.elapsedText(at: t0.addingTimeInterval(769.9)), "12:49")
    }

    func testFormatMatchesFigmaSamples() {
        XCTAssertEqual(SessionStatus.format(seconds: 192), "03:12")
        XCTAssertEqual(SessionStatus.format(seconds: 768), "12:48")
        XCTAssertEqual(SessionStatus.format(seconds: 321), "05:21")
        XCTAssertEqual(SessionStatus.format(seconds: 0), "00:00")
        XCTAssertEqual(SessionStatus.format(seconds: 59), "00:59")
        XCTAssertEqual(SessionStatus.format(seconds: 3_600), "60:00")
        XCTAssertEqual(SessionStatus.format(seconds: 7_507), "125:07")
        XCTAssertEqual(SessionStatus.format(seconds: -5), "00:00")
    }

    func testClockGoingBackwardsNeverNegative() {
        var status = SessionStatus()
        status.begin(at: t0)
        XCTAssertEqual(status.elapsedSeconds(at: t0.addingTimeInterval(-30)), 0)
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(-30)), 0)
    }

    // MARK: 上报用量：只算麦克风开着的时间

    func testActiveSecondsWithoutPauseEqualsWallTime() {
        var status = SessionStatus()
        status.begin(at: t0)
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(95.9)), 95)
    }

    func testPausedTimeIsNotCounted() {
        // 说 2 分钟，暂停 30 分钟，再说 1 分钟：报 3 分钟，不是 33 分钟。
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause(at: t0.addingTimeInterval(120))
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(120 + 1_800)), 120, "暂停期间停表")
        status.resume(at: t0.addingTimeInterval(120 + 1_800))
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(120 + 1_800 + 60)), 180)
        XCTAssertEqual(status.elapsedSeconds(at: t0.addingTimeInterval(120 + 1_800 + 60)), 1_980, "胶囊计时仍是墙钟总时长")
    }

    func testFractionsAcrossSegmentsAddUpBeforeRounding() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause(at: t0.addingTimeInterval(10.6))
        status.resume(at: t0.addingTimeInterval(20))
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(30.6)), 21)
    }

    func testEndedWhilePausedReportsActiveTimeOnly() {
        // 暂停中被服务端结束：先取用量再 end()，取到的是暂停前收音的时长。
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause(at: t0.addingTimeInterval(45))
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(3_600)), 45)
        status.end()
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(3_600)), 0)
    }

    func testRepeatedPauseOrResumeDoesNotMoveTheClock() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause(at: t0.addingTimeInterval(30))
        XCTAssertFalse(status.pause(at: t0.addingTimeInterval(90)))
        status.resume(at: t0.addingTimeInterval(100))
        XCTAssertFalse(status.resume(at: t0.addingTimeInterval(200)), "重复继续不能把起点往后挪")
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(210)), 140)
    }

    func testBeginAgainResetsActiveTime() {
        var status = SessionStatus()
        status.begin(at: t0)
        status.pause(at: t0.addingTimeInterval(50))
        status.begin(at: t0.addingTimeInterval(100))
        XCTAssertEqual(status.activeSeconds(at: t0.addingTimeInterval(105)), 5)
    }

    func testNoSessionHasNoActiveTime() {
        XCTAssertEqual(SessionStatus().activeSeconds(at: t0), 0)
    }
}
