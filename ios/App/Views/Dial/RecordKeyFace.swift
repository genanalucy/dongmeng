import SwiftUI
import LiveTransCore

/// 录音键键面，单向转盘和面对面底栏共用。Figma `20:3963`：待机 `20:3958`、录音中 `20:3959`（88 组件，按 65.008pt 键换算）。
///
/// - 待机、已暂停：橙点，填 `#FFA27D`、内描边 `#F9804F` 4（`21:6237` 已暂停和待机一样）。
/// - 录音中：实心 `#F9804F` 圆盘 32 + `#151515` 方块 13、圆角 3。
/// - 呼吸光环：Figma 没有，2026-11-29 决定沿用模式键选中环 `20:3975`，贴井外侧一圈实心 `#F9804F`、粗 5、无模糊；
///   只有光环呼吸（`Breathing`：透明度 15%–100%，3.2s），井、圆盘、方块保持 100%。减弱动态效果时光环静止在 100%。
///   见 DECISIONS.md「状态胶囊」2026-11-29。
struct RecordKeyFace: View {
    /// 画录音中的停止键；false 画待机橙点。
    var showsStop: Bool
    /// 画呼吸光环。
    var showsHalo: Bool
    /// 只给截图入口用：把呼吸冻结在第几秒。nil 时按真实时间走。
    var frozenAt: Double?
    /// 1pt 画板长度在屏幕上的长度。
    var unit: CGFloat

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    /// 这一轮呼吸的起点。每次光环出现都从 100% 开始。
    @State private var haloStart = Date()

    static let diameter: CGFloat = 65.008
    private static let k: CGFloat = diameter / 88
    static let dot: CGFloat = 32 * k          // 23.640
    /// 4 × k = 2.95501；沿用转盘原来的 2.955，现有截图逐字节不变。
    static let dotStroke: CGFloat = DialLayout.dotStroke
    static let stopSquare: CGFloat = 13 * k   // 9.603
    static let stopRadius: CGFloat = 3 * k    // 2.216
    static let haloWidth: CGFloat = 5 * k     // 3.694，外径 72.395

    var body: some View {
        ZStack {
            if showsHalo { halo }
            // 井要固定尺寸：光环的框比井大，不固定的话井会跟着撑到光环外径，把光环盖住。
            Circle().fill(LT.Color.pressed)
                .frame(width: Self.diameter * unit, height: Self.diameter * unit)
            if showsStop {
                Circle()
                    .fill(LT.Color.accent)
                    .frame(width: Self.dot * unit, height: Self.dot * unit)
                // Figma 圆角没有平滑，用普通圆角。
                RoundedRectangle(cornerRadius: Self.stopRadius * unit, style: .circular)
                    .fill(LT.Color.page)
                    .frame(width: Self.stopSquare * unit, height: Self.stopSquare * unit)
            } else {
                Circle()
                    .strokeBorder(LT.Color.accent, lineWidth: Self.dotStroke * unit)
                    .background(Circle().fill(LT.Color.accentLight))
                    .frame(width: Self.dot * unit, height: Self.dot * unit)
            }
        }
        .frame(width: Self.diameter * unit, height: Self.diameter * unit)
        .onChange(of: showsHalo) { _, on in
            if on { haloStart = .now }
        }
    }

    @ViewBuilder private var halo: some View {
        let outer = (Self.diameter + 2 * Self.haloWidth) * unit
        let ring = Circle()
            .strokeBorder(LT.Color.accent, lineWidth: Self.haloWidth * unit)
            .frame(width: outer, height: outer)
            .allowsHitTesting(false)
        if let frozenAt {
            ring.opacity(Breathing.opacity(at: frozenAt))
        } else if reduceMotion {
            ring
        } else {
            TimelineView(.animation) { context in
                ring.opacity(Breathing.opacity(at: context.date.timeIntervalSince(haloStart)))
            }
        }
    }
}

/// 截图入口用：底栏录音键固定在「录音中」，呼吸冻结在某一刻。
struct RecordKeyPreview: Equatable {
    var frozenAt: Double

    /// t = 0：光环 100%。
    static let full = RecordKeyPreview(frozenAt: 0)
    /// t = 1.6：光环最暗 15%。
    static let dim = RecordKeyPreview(frozenAt: 1.6)
}
