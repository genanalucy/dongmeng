import Foundation

/// 转盘排序和字母环的统一规则：不按界面语言写死分支，而是用「当前界面语言」自己的排序习惯。
///
/// - 顺序：把各语言在这种界面语言里的名字，用这种语言的系统排序规则排（和 iPhone 通讯录一样）。
///   中文界面按拼音，正好就是设计稿的顺序；英文界面按 A–Z。
/// - 字母：名字第一个字转写成拉丁字母后的首字母。中文是拼音首字母（英语 → Y），
///   英文、法文等是去掉重音后的首字母（Español → E）。
///   转写不出 A–Z 的（日文假名、西里尔字母等）返回 nil：那种界面语言需要另做索引设计。
public enum LanguageCollation {
    /// 按 `locale` 的排序规则排好的下标。名字相同时保持原来的先后。
    public static func sortedIndices(of names: [String], locale: Locale) -> [Int] {
        names.indices.sorted { a, b in
            switch compare(names[a], names[b], locale: locale) {
            case .orderedAscending: return true
            case .orderedDescending: return false
            case .orderedSame: return a < b
            }
        }
    }

    public static func compare(_ lhs: String, _ rhs: String, locale: Locale) -> ComparisonResult {
        lhs.compare(rhs, options: [.caseInsensitive, .widthInsensitive, .numeric], range: nil, locale: locale)
    }

    /// 名字在字母环上的字母（A–Z）。
    public static func indexLetter(of name: String, locale: Locale) -> Character? {
        guard let first = name.first else { return nil }
        let latin = String(first)
            .applyingTransform(.toLatin, reverse: false)?
            .applyingTransform(.stripDiacritics, reverse: false) ?? String(first)
        // 不按 locale 转大写：土耳其语会把 i 变成带点的 İ，落不到 A–Z。
        guard let letter = latin.uppercased().first,
              let ascii = letter.asciiValue, (65...90).contains(ascii) else { return nil }
        return letter
    }
}
