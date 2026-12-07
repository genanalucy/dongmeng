import Foundation

/// 一次翻译会话在顶栏状态胶囊上的状态（Figma `21:5985` / `21:6108` / `21:6237`）。
///
/// 语义（Ralph 2026-11-27 确认）：
/// - 翻译一直在跑（实时字幕、耳机播报）。
/// - 「录音」= 把这段对话存进存档。存档还没做（历史同步没接上），现在只在内存里记一个标记。
/// - 「已暂停」= 麦克风停了，会话还活着，可以继续或「结束并保存」。后端会话不能暂停 / 恢复，
///   所以暂停只是 App 端停止收音、不往上推音频，**不**发 finish、**不**调 /end。
/// - 计时 = 整个会话的总时长（墙钟时间，暂停期间照样走）。
/// - 上报用量 = 只算麦克风真正开着的时间（`activeSeconds`）：暂停停表，继续再接着算。
///   服务端直接信客户端报的秒数，所以暂停的时间绝不能算进去。
///
/// 这里只放纯状态和计时，方便在 LiveTransCore 里做单元测试；收音、网络在 App 的 `TranslationController`。
public struct SessionStatus: Equatable, Sendable {
    /// 胶囊上显示哪一态。
    public enum Capsule: Equatable, Sendable {
        /// 翻译中，未录音（`21:5985`）。
        case translating
        /// 翻译中，录音中（`21:6108`）。
        case recording
        /// 已暂停（`21:6237`）。
        case paused
    }

    /// 会话开始收音的时刻；`nil` 表示没有进行中的会话。
    public private(set) var startedAt: Date?
    /// 这段对话要不要存档。
    public private(set) var isRecording = false
    /// 麦克风停了，但会话还在。
    public private(set) var isPaused = false
    /// 之前几段收音累计的秒数（不含正在进行的这一段）。
    private var activeBefore: TimeInterval = 0
    /// 正在进行的这一段收音从什么时候开始；暂停时为 `nil`。
    private var activeSince: Date?

    public init() {}

    public var isActive: Bool { startedAt != nil }

    /// 有会话时：暂停优先，其次录音，否则翻译中。没有会话时不显示胶囊。
    public var capsule: Capsule? {
        guard isActive else { return nil }
        if isPaused { return .paused }
        return isRecording ? .recording : .translating
    }

    /// 服务端说可以开始了、麦克风已经开起来时调用。新会话一律从「翻译中，未录音」开始。
    public mutating func begin(at date: Date) {
        startedAt = date
        isRecording = false
        isPaused = false
        activeBefore = 0
        activeSince = date
    }

    /// 会话结束（正常结束、失败、被顶掉都走这里）。
    public mutating func end() {
        startedAt = nil
        isRecording = false
        isPaused = false
        activeBefore = 0
        activeSince = nil
    }

    /// 返回值表示状态有没有变；没有会话时什么都不做。
    @discardableResult
    public mutating func setRecording(_ recording: Bool) -> Bool {
        guard isActive, isRecording != recording else { return false }
        isRecording = recording
        return true
    }

    /// 暂停：停表，把这一段收音时长记进累计。
    @discardableResult
    public mutating func pause(at now: Date = Date()) -> Bool {
        guard isActive, !isPaused else { return false }
        isPaused = true
        if let activeSince { activeBefore += max(0, now.timeIntervalSince(activeSince)) }
        activeSince = nil
        return true
    }

    /// 继续：从 `now` 起重新计收音时长。
    @discardableResult
    public mutating func resume(at now: Date = Date()) -> Bool {
        guard isActive, isPaused else { return false }
        isPaused = false
        activeSince = now
        return true
    }

    /// 会话总时长（秒，向下取整）。时钟往回拨时不出负数。
    public func elapsedSeconds(at now: Date) -> Int {
        guard let startedAt else { return 0 }
        return max(0, Int(now.timeIntervalSince(startedAt)))
    }

    /// 麦克风真正开着的总秒数（向下取整），不含暂停的时间。上报用量用这个，不用 `elapsedSeconds`。
    public func activeSeconds(at now: Date) -> Int {
        guard isActive else { return 0 }
        let current = activeSince.map { max(0, now.timeIntervalSince($0)) } ?? 0
        return max(0, Int(activeBefore + current))
    }

    public func elapsedText(at now: Date) -> String {
        Self.format(seconds: elapsedSeconds(at: now))
    }

    /// `mm:ss`，和 Figma 的 03:12 / 12:48 / 05:21 一样补零。超过 99 分钟时分钟位照常变多（例如 `125:07`），不换成小时。
    public static func format(seconds: Int) -> String {
        let s = max(0, seconds)
        let minutes = s / 60
        let rest = s % 60
        return (minutes < 10 ? "0" : "") + String(minutes) + ":" + (rest < 10 ? "0" : "") + String(rest)
    }
}
