<!-- 副本：Quinn 验收原文，QA-REPORT-R4。除路径说明外未改结论。 -->

> **路径说明：** 下文中的 `/workspace/...` 路径是 Lisa 本机工作副本，不在本仓库里，克隆 `RCJ-Ralph/livetrans-ios` 的人看不到这些文件。规格与方法见 [`../FIGMA-SPEC.md`](../FIGMA-SPEC.md)。验收已通过的最新 App 截图（CI v9，head `10d7907`）见 [`../evidence/`](../evidence/)。各轮当时的完整本机路径见 [`../README.md`](../README.md) 附录 A。

# PR #1 第四轮复测（主屏，head fb9e06b，2026-11-26 13:21 AEST）
结论：**按 0.5pt 标准仍未通过，但无阻断、无严重问题**，只剩 1 个一般问题和 1 个轻微问题。像素详情 /workspace/qa/pr1-v8/REPORT.md；Appetize 截图 /workspace/qa/pr1-v8/appetize/（约 2.5 分钟）。

## 已通过
1. 语言代码胶囊：CI 中 IND/ESP 中英文都完整显示；Appetize 首次打开显示 USA，选中印地语、西班牙语显示 IND、ESP，都没有省略号（03,05,07）。
2. 交换后打开转盘：不重叠，最小间隙 14.13pt；顺序为 印尼语→英语→越南语→中文→阿拉伯语→波兰语。Appetize 来回交换两次都正常（09,12）。
3. Night owl 问候行中心 196.50（Δ0），间距 17pt；Good morning 宽 233.67。
6. 英文全名完整（Ukrainian、Indonesian 等），英文界面下乌克兰语也在 W。
回归：颜色、转盘几何、CHN/USA、菜单图标、麦克风被拒后的问候语、拖动，都正常。

## 剩余问题
- 一般 #4 外圈标签：尺寸比上一轮明显收紧，但仍有超差。−25° dcx +1.17；+12° dcx −1.00；−12° 高 +0.67、dcx +0.83；英语胶囊 39.67×24.67 vs 40.33×24.00；中文 dcy +0.67；−40° dcx/dcy ±0.67（labels_dial-open.png、dial_open_sbs_figma-left_v7-right.png）。
- 轻微 #5 菜单高光：已经是左上月牙，方向正确；但 Figma 的更细更亮、集中在左上缘，右下还有一道弱边光，App 的更宽更软（menu_btn_figma_left_app_right_x3.png）。

## 需确认（设计问题，非缺陷）
- 英文界面下，字母环仍按中文拼音首字母（Hindi→Y、Ukrainian→W）。Figma 只有中文稿；英文界面是否应按英文首字母，需要设计决定。
- Appetize 上的转盘标签现在显示英文（之前是中文），应该是跟随设备语言，请确认这是预期行为。
- 未测：关闭菜单后问候语是否还在（Appetize 延迟约 3 秒，没测成；所有截图中问候语都在）。
