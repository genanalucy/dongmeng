import SwiftUI
import UIKit

/// 沿圆弧排的一行字，对应设计稿语言名的 SVG `textPath`（`text-anchor: middle`）。
///
/// 设计稿里语言名不是整块转一个角度，而是每个字按自己在弧上的位置单独转角，整行顺着圆弯下去。
/// 这里先量每个字的宽度，算出每个字的中点离整行中点沿弧有多远；画的时候按半径换成角度。
/// 中文、英文以及以后加的界面语言都走这一套，不按语言写分支。
/// 字距、字号一律不改：名字长了就占更长的弧，相邻名字按同样的空隙往外排（`LanguageDial.NameTrack`）。
struct ArcLabel {
    struct Glyph {
        let text: String
        /// 字的中点沿弧离整行中点的距离（和字号同一单位，向顺时针为正）。
        let offset: CGFloat
    }

    let glyphs: [Glyph]
    /// 整行沿弧的长度。
    let length: CGFloat

    /// 量字宽并排好。`widthScale`：画的时候横向再缩多少（转盘统一收 0.975，见 `LanguageDial.labelScale`），量宽时一起算进去。
    static func make(_ text: String, fontName: String, size: CGFloat, widthScale: CGFloat = 1) -> ArcLabel {
        let characters = text.map { String($0) }
        let widths: [CGFloat]
        if let font = UIFont(name: fontName, size: size) {
            widths = characters.map { ($0 as NSString).size(withAttributes: [.font: font]).width * widthScale }
        } else {
            assertionFailure("字体 \(fontName) 没注册上，转盘语言名量不出宽度")
            widths = characters.map { _ in size * 0.6 * widthScale }
        }
        let length = widths.reduce(0, +)
        var cursor = -length / 2
        var glyphs: [Glyph] = []
        for (character, width) in zip(characters, widths) {
            glyphs.append(Glyph(text: character, offset: cursor + width / 2))
            cursor += width
        }
        return ArcLabel(glyphs: glyphs, length: length)
    }
}
