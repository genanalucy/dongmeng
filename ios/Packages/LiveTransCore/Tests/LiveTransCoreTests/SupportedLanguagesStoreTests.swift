import XCTest
@testable import LiveTransCore

final class SupportedLanguagesStoreTests: XCTestCase {
    private var defaults: UserDefaults!
    private var suite: String!

    /// 转盘上的 27 种。
    private let known: Set<String> = [
        "ar", "pl", "de", "ru", "fr", "fil", "km", "ko", "nl", "cs", "lo", "ms", "my", "pt",
        "ja", "sv", "th", "tr", "uk", "es", "el", "it", "hi", "id", "en", "vi", "zh",
    ]

    private struct Offline: Error {}

    override func setUp() {
        super.setUp()
        suite = "SupportedLanguagesStoreTests.\(UUID().uuidString)"
        defaults = UserDefaults(suiteName: suite)
    }

    override func tearDown() {
        defaults.removePersistentDomain(forName: suite)
        super.tearDown()
    }

    @MainActor
    func testNoCacheAndOfflineUsesBuiltInFourNeverAll() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        XCTAssertEqual(store.source, .builtIn)
        await store.refreshOnce { throw Offline() }
        XCTAssertEqual(store.source, .builtIn)
        XCTAssertEqual(store.list.codes, ["zh", "en", "fr", "vi"])
        XCTAssertEqual(store.enabledCodes.count, 4)
        XCTAssertFalse(store.isEnabled("es"))
        XCTAssertNil(defaults.data(forKey: SupportedLanguagesStore.cacheKey), "失败不能写缓存")
    }

    @MainActor
    func testSuccessReplacesAndCaches() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        await store.refreshOnce { SupportedLanguageList(version: "v2", codes: ["zh", "en", "ja"]) }
        XCTAssertEqual(store.source, .network)
        XCTAssertEqual(store.list.codes, ["zh", "en", "ja"])
        XCTAssertTrue(store.isEnabled("ja"))
        XCTAssertFalse(store.isEnabled("fr"))

        // 下次启动离线：用缓存，不回到内置四种。
        let next = SupportedLanguagesStore(defaults: defaults, known: known)
        XCTAssertEqual(next.source, .cache)
        await next.refreshOnce { throw Offline() }
        XCTAssertEqual(next.source, .cache)
        XCTAssertEqual(next.list, SupportedLanguageList(version: "v2", codes: ["zh", "en", "ja"]))
    }

    @MainActor
    func testFetchesOnlyOnce() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        await store.refreshOnce { SupportedLanguageList(version: "a", codes: ["zh", "en"]) }
        await store.refreshOnce {
            XCTFail("第二次不该再请求")
            return SupportedLanguageList(version: "b", codes: ["zh", "ja"])
        }
        XCTAssertEqual(store.list.version, "a")
    }

    @MainActor
    func testFailureThenSuccessUpdatesList() async {
        // 国区首次启动：联网授权弹窗还没点，第一次失败；下次（回到前台）再取就成功。
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        await store.refreshOnce { throw Offline() }
        XCTAssertEqual(store.source, .builtIn)
        await store.refreshOnce { SupportedLanguageList(version: "v3", codes: ["zh", "en", "ja", "ko"]) }
        XCTAssertEqual(store.source, .network)
        XCTAssertEqual(store.list.codes, ["zh", "en", "ja", "ko"])
        XCTAssertNotNil(defaults.data(forKey: SupportedLanguagesStore.cacheKey))
        await store.refreshOnce {
            XCTFail("成功以后不该再请求")
            return SupportedLanguageList(version: "v4", codes: ["zh", "es"])
        }
        XCTAssertEqual(store.list.version, "v3")
    }

    @MainActor
    func testInvalidListIsRetriedLater() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        await store.refreshOnce { SupportedLanguageList(version: "bad", codes: ["zh"]) }
        XCTAssertEqual(store.source, .builtIn)
        await store.refreshOnce { SupportedLanguageList(version: "good", codes: ["zh", "en", "ja"]) }
        XCTAssertEqual(store.list.version, "good")
    }

    @MainActor
    func testConcurrentCallsFetchOnlyOnce() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        let calls = CallCounter()
        let gate = Gate()
        let first = Task {
            await store.refreshOnce {
                await calls.hit()
                await gate.wait()
                return SupportedLanguageList(version: "a", codes: ["zh", "en"])
            }
        }
        // 等第一次请求真的发出去（停在 gate 上）。
        while await calls.count == 0 { await Task.yield() }
        await store.refreshOnce {
            await calls.hit()
            return SupportedLanguageList(version: "b", codes: ["zh", "ja"])
        }
        let during = await calls.count
        XCTAssertEqual(during, 1, "第一次还没回来时，第二次不该再发请求")
        await gate.open()
        await first.value
        XCTAssertEqual(store.list.version, "a")
        let total = await calls.count
        XCTAssertEqual(total, 1)
    }

    @MainActor
    func testInvalidServerListIsTreatedAsFailure() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        // 只有一种、或全是转盘上没有的代码：都不能用，保持内置四种。
        await store.refresh { SupportedLanguageList(version: "x", codes: ["zh"]) }
        XCTAssertEqual(store.source, .builtIn)
        await store.refresh { SupportedLanguageList(version: "y", codes: ["xx", "yy", "zz"]) }
        XCTAssertEqual(store.source, .builtIn)
        await store.refresh { SupportedLanguageList(version: "z", codes: []) }
        XCTAssertEqual(store.list.codes, ["zh", "en", "fr", "vi"])
        XCTAssertNil(defaults.data(forKey: SupportedLanguagesStore.cacheKey))
    }

    @MainActor
    func testSanitizeDropsUnknownDuplicatesAndCase() async {
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        await store.refresh { SupportedLanguageList(version: "s", codes: ["ZH", "en", "en", "tlh", " fr "]) }
        XCTAssertEqual(store.list.codes, ["zh", "en", "fr"])
    }

    @MainActor
    func testCorruptCacheFallsBackToBuiltIn() {
        defaults.set(Data("not json".utf8), forKey: SupportedLanguagesStore.cacheKey)
        let store = SupportedLanguagesStore(defaults: defaults, known: known)
        XCTAssertEqual(store.source, .builtIn)
        XCTAssertEqual(store.list.codes, ["zh", "en", "fr", "vi"])
    }

    @MainActor
    func testFixedListNeverTouchesNetworkOrCache() async {
        defaults.set(try? JSONEncoder().encode(SupportedLanguageList(version: "c", codes: ["zh", "ja"])),
                     forKey: SupportedLanguagesStore.cacheKey)
        let store = SupportedLanguagesStore(defaults: defaults, known: known, fixed: .builtIn)
        XCTAssertEqual(store.source, .fixed)
        await store.refreshOnce {
            XCTFail("截图模式不能联网")
            return SupportedLanguageList(version: "n", codes: ["zh", "es"])
        }
        await store.refresh {
            XCTFail("截图模式不能联网")
            return SupportedLanguageList(version: "n", codes: ["zh", "es"])
        }
        XCTAssertEqual(store.list.codes, ["zh", "en", "fr", "vi"])
    }

    @MainActor
    func testBuiltInIsExactlyFour() {
        XCTAssertEqual(SupportedLanguageList.builtIn.codes, ["zh", "en", "fr", "vi"])
    }
}

/// 记请求次数。
private actor CallCounter {
    private(set) var count = 0
    func hit() { count += 1 }
}

/// 让假请求停在半路，等测试放行。
private actor Gate {
    private var isOpen = false
    private var waiters: [CheckedContinuation<Void, Never>] = []

    func wait() async {
        guard !isOpen else { return }
        await withCheckedContinuation { waiters.append($0) }
    }

    func open() {
        isOpen = true
        waiters.forEach { $0.resume() }
        waiters = []
    }
}
