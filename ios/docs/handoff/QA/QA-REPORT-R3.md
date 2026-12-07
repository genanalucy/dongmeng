<!-- 副本：Quinn 验收原文，QA-REPORT-R3。除路径说明外未改结论。 -->

> **路径说明：** 下文中的 `/workspace/...` 路径是 Lisa 本机工作副本，不在本仓库里，克隆 `RCJ-Ralph/livetrans-ios` 的人看不到这些文件。规格与方法见 [`../FIGMA-SPEC.md`](../FIGMA-SPEC.md)。验收已通过的最新 App 截图（CI v9，head `10d7907`）见 [`../evidence/`](../evidence/)。各轮当时的完整本机路径见 [`../README.md`](../README.md) 附录 A。

# PR #1 第三轮复测（主屏，head 8112d08，2026-11-26 12:45 AEST）
结论：**未通过**，剩 2 个严重问题和 4 个一般问题。证据：/workspace/qa/pr1-v7/（像素，CI v6 原生 1179 宽）与 /workspace/qa/pr1-v7/appetize/01-12（交互）。

## 本轮已通过
- 乌克兰语回到 W（dial-ukrainian.png；Appetize 点 W 选中乌克兰语 03）。U 没有语言，点了不动（04），符合拼音规则。
- 麦克风被拒后问候语还在，位置与正常主屏逐像素一致（greeting-mic-denied.png；Appetize 10，菜单打开时也在 11）。
- “Good morning” 宽 233.67 = Figma；CHN 24.33×26.67、USA 21.33×26.33，均在 0.5pt 内；菜单图标 21.33×15.33。
- 颜色：标志 #F9804F，录音点填充 #FFA27D、描边 #F9804F，模式环 #C3C2B7；空闲时只有标志和录音点是橙色。
- 截图是原生 1179 宽（不再是补列）。
- 回归：转盘几何 ≤0.35pt、拖动换语言、点字母、⇆ 交换、文件夹都正常。
- 指定的 dial-greek/hindi/ukrainian/open 图外圈不重叠（最小间隙 8.07pt）。

## 遗留问题
### 严重
1. 语言代码胶囊出现省略号：dial-hindi.png 右侧目标胶囊显示 “I...”，应为 IND（zoom_targetpill_dial-hindi.png）；Appetize 转盘刚打开、选中西班牙语时右侧胶囊显示 “E…”，应为 ESP（appetize/02）。
2. 交换后打开转盘时外圈重叠：swap-open-after.png 选中“中文”时，左侧“英语/阿拉伯语/越南语/波兰语”挤成一团，顺序也乱（crop_swap-open-after.png）。普通选中态是好的，问题出在交换之后。
### 一般
3. Night owl 问候行：17pt 间距正确，但整行中心 195.17，应为 196.50（偏左 1.33pt）（nightowl_greeting_center_guides.png）。
4. 外圈语言名改成 Bold 后偏大：−40° 45.33×41.00 vs Figma 44.00×40.00；−25° 38.00×25.00 vs 37.00×24.33；中文 25.00×19.00 vs 24.33×18.33（偏大 0.67–1.33pt）。建议用 Semibold 或对照 Figma 字重再调（dial_open_sbs_figma-left_v6-right.png）。
5. 菜单键玻璃高光：Figma 是左上角月牙形高光，App 是均匀一圈描边（menu_btn_figma_left_app_right_x3.png）。
6. CI 截图：dial-*-en.png 和中文图字节完全相同（仍是中文界面），也缺 dial-hindi-en.png；greeting-nightowl.png 与 main-logo.png 相同。英文 UI 的 “Ukrainian” 等全名无法验证，请让 CI 真正切换到英文后再拍。
### 未测
- 关闭菜单后问候语是否还在（Appetize 会话提前结束）。
