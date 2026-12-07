import XCTest
@testable import LiveTransCore

final class BreathingTests: XCTestCase {
    func testKeyPhases() {
        XCTAssertEqual(Breathing.opacity(at: 0), 1.0, accuracy: 1e-9)
        XCTAssertEqual(Breathing.opacity(at: 0.8), 0.575, accuracy: 1e-9)
        XCTAssertEqual(Breathing.opacity(at: 1.6), 0.15, accuracy: 1e-9)
        XCTAssertEqual(Breathing.opacity(at: 2.4), 0.575, accuracy: 1e-9)
        XCTAssertEqual(Breathing.opacity(at: 3.2), 1.0, accuracy: 1e-9)
    }

    func testRepeatsEveryPeriod() {
        for t in stride(from: 0.0, to: 3.2, by: 0.1) {
            XCTAssertEqual(Breathing.opacity(at: t + 3.2), Breathing.opacity(at: t), accuracy: 1e-9)
            XCTAssertEqual(Breathing.opacity(at: t + 32), Breathing.opacity(at: t), accuracy: 1e-9)
        }
        XCTAssertEqual(Breathing.opacity(at: 4.8), 0.15, accuracy: 1e-9)
    }

    func testStaysWithinRange() {
        for step in 0...640 {
            let value = Breathing.opacity(at: Double(step) * 0.01)
            XCTAssertGreaterThanOrEqual(value, 0.15 - 1e-9)
            XCTAssertLessThanOrEqual(value, 1.0 + 1e-9)
        }
    }

    func testFallsThenRisesWithinOnePeriod() {
        XCTAssertGreaterThan(Breathing.opacity(at: 0.4), Breathing.opacity(at: 1.2))
        XCTAssertLessThan(Breathing.opacity(at: 2.0), Breathing.opacity(at: 2.8))
    }

    func testStartsAtFullOpacityForBadInput() {
        XCTAssertEqual(Breathing.opacity(at: -1), 1.0)
        XCTAssertEqual(Breathing.opacity(at: .nan), 1.0)
        XCTAssertEqual(Breathing.opacity(at: .infinity), 1.0)
    }
}
