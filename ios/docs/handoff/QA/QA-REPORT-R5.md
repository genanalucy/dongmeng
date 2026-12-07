<!-- 副本：Quinn 验收原文，QA-REPORT-R5。除路径说明外未改结论。 -->

> **路径说明：** 下文中的 `/workspace/...` 路径是 Lisa 本机工作副本，不在本仓库里，克隆 `RCJ-Ralph/livetrans-ios` 的人看不到这些文件。规格与方法见 [`../FIGMA-SPEC.md`](../FIGMA-SPEC.md)。验收已通过的最新 App 截图（CI v9，head `10d7907`）见 [`../evidence/`](../evidence/)。各轮当时的完整本机路径见 [`../README.md`](../README.md) 附录 A。

# PR #1 第五轮复测（主屏，head 8498515，2026-11-26 13:45 AEST）
结论：**未通过**。剩 1 个严重问题、1 个一般问题、2 个轻微问题。像素详情 /workspace/qa/pr1-v9/REPORT.md；Appetize 截图 /workspace/qa/pr1-v9/appetize/（约 2.5 分钟）。

## 已通过
- #5 菜单高光：左上是细月牙，右下有弱边光，结构与 Figma 一致（menu_btn_figma_left_app_right_x3.png）。
- 关闭菜单后问候语还在：greeting-after-menu.png 与 main-idle 逐像素相同；Appetize 上打开、关闭菜单后问候语也一直在（13,14）。
- 英语胶囊 40.33×24.33 @(176.00,552.00)，在容差内；所有外圈标签中心都 ≤0.5pt。
- 选中的字母（CI）：英文界面 English=E、Ukrainian=U、Hindi=H、Spanish=S、Greek=G；中文界面 Y/W/Y/X/X，都对。
- Appetize 英文界面点字母：E→English，U→Ukrainian，R→Russian，T→Thai。
- 回归：胶囊无省略号；交换后打开不重叠（最小间隙 13.92）；Night owl 居中；颜色和几何正常。

## 剩余问题
1. 严重｜英文界面外圈的语言顺序还是按中文拼音排，只换了字母，所以字母和语言对不上。例如 dial-ukrainian-en 选中 U，右边却紧挨着 Spanish、Greek；dial-english-en 选中 E，两旁是 Italian、Hindi、Indonesian、Vietnamese、Chinese（ring_dial-*-en.png）。期望：英文界面外圈按英文名字母序排，和字母环对齐。
2. 一般｜英文界面一个字母对应多种语言时：点 S 选中的是 Swedish（SWE），不是 Spanish（appetize/11）。需要规定点字母选哪一个（例如该字母下按字母序的第一个，Spanish 在 Swedish 前面），并且外圈排序修好后再测。
3. 轻微｜点环最左侧淡色字母（约 B 的位置）跳到了 P/Polish，再点两次没反应（appetize/05-07）。可能是该字母下没有语言，或者点击区域判断有误。
4. 轻微｜外圈有 3 个标签的尺寸超 0.5pt：−25° 处高 +0.67，−12° 处高 +0.67，+12° 处宽 +0.67（labels_dial-open.png）。
- 备注：菜单高光左上峰值亮度 170，Figma 是 177，弧长略短，可以接受。H、G 两个字母这轮没来得及在 Appetize 上点。
