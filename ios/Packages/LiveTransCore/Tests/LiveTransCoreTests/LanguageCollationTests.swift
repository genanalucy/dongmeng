import Foundation
import XCTest
@testable import LiveTransCore

final class LanguageCollationTests: XCTestCase {
    /// 设计稿拨盘的顺序和字母（`00_tokens-and-motion.md` 的 27 语列表）。
    private let designOrder: [(name: String, letter: Character)] = [
        ("阿拉伯语", "A"), ("波兰语", "B"), ("德语", "D"), ("俄语", "E"), ("法语", "F"),
        ("菲律宾语", "F"), ("高棉语", "G"), ("韩语", "H"), ("荷兰语", "H"), ("捷克语", "J"),
        ("老挝语", "L"), ("马来语", "M"), ("缅甸语", "M"), ("葡萄牙语", "P"), ("日语", "R"),
        ("瑞典语", "R"), ("泰语", "T"), ("土耳其语", "T"), ("乌克兰语", "W"), ("西班牙语", "X"),
        ("希腊语", "X"), ("意大利语", "Y"), ("印地语", "Y"), ("印尼语", "Y"), ("英语", "Y"),
        ("越南语", "Y"), ("中文", "Z"),
    ]

    /// 中文界面按系统的拼音排序，排出来必须和设计稿一模一样，不管输入顺序。
    func testChineseCollationReproducesDesignOrder() {
        let zh = Locale(identifier: "zh-Hans")
        let expected = designOrder.map(\.name)
        for shuffled in [expected.reversed(), expected.shuffled(), expected.shuffled()] {
            let names = Array(shuffled)
            let sorted = LanguageCollation.sortedIndices(of: names, locale: zh).map { names[$0] }
            XCTAssertEqual(sorted, expected)
        }
    }

    func testChineseLettersArePinyinInitials() {
        let zh = Locale(identifier: "zh-Hans")
        for (name, letter) in designOrder {
            XCTAssertEqual(LanguageCollation.indexLetter(of: name, locale: zh), letter, name)
        }
    }

    func testEnglishSortsAlphabetically() {
        let en = Locale(identifier: "en")
        let names = ["Vietnamese", "Arabic", "Chinese", "Czech", "Filipino", "French", "English", "Dutch"]
        let sorted = LanguageCollation.sortedIndices(of: names, locale: en).map { names[$0] }
        XCTAssertEqual(sorted, ["Arabic", "Chinese", "Czech", "Dutch", "English", "Filipino", "French", "Vietnamese"])
        XCTAssertEqual(LanguageCollation.indexLetter(of: "English", locale: en), "E")
    }

    /// 以后加别的拉丁字母界面：重音去掉再取首字母；土耳其语的 i 也不能变成 İ。
    func testOtherLatinLanguagesUseBaseLetter() {
        XCTAssertEqual(LanguageCollation.indexLetter(of: "Español", locale: Locale(identifier: "es")), "E")
        XCTAssertEqual(LanguageCollation.indexLetter(of: "Ελληνικά", locale: Locale(identifier: "el")), "E")
        XCTAssertEqual(LanguageCollation.indexLetter(of: "İngilizce", locale: Locale(identifier: "tr")), "I")
        XCTAssertEqual(LanguageCollation.indexLetter(of: "ingilizce", locale: Locale(identifier: "tr")), "I")
    }

    func testEmptyNameHasNoLetter() {
        XCTAssertNil(LanguageCollation.indexLetter(of: "", locale: Locale(identifier: "en")))
    }
}
