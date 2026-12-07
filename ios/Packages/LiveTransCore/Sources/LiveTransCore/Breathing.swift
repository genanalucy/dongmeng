import Foundation

/// 录音键呼吸：只变透明度，15%–100%，一个周期 3.2 秒。
///
/// 数值出自 Figma 状态胶囊组件集 `7:138` 的说明（「正在进行时可加橙色呼吸光晕（只变透明度 15%–100%，3.2s）」）；
/// 录音键组件 `20:3963` 本身没有说明、没有呼吸图层，也没有动效原型，TODO 第 4 项要求「用同一套语言」。
/// 曲线 Figma 没给，这里用余弦：开始时 100%，1.6 秒落到 15%，3.2 秒回到 100%，两头缓入缓出。
public enum Breathing {
    public static let period: Double = 3.2
    public static let minOpacity: Double = 0.15
    public static let maxOpacity: Double = 1.0

    /// `elapsed`：这一轮呼吸开始后过了多少秒。负数、非有限值都当作起点（100%）。
    public static func opacity(at elapsed: Double) -> Double {
        guard elapsed.isFinite, elapsed > 0 else { return maxOpacity }
        let phase = elapsed.truncatingRemainder(dividingBy: period) / period
        let wave = (1 + cos(2 * Double.pi * phase)) / 2
        return minOpacity + (maxOpacity - minOpacity) * wave
    }
}
