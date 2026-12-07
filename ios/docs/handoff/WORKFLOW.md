# LiveTrans 工作流程

面向之后在 `RCJ-Ralph/livetrans-ios` 上接手的人（包括 Claude）。所有时间均为布里斯班时间（AEST，UTC+10）。

## 硬性规则（必须遵守）

1. **不要修改** `genanalucy/dongmeng`（同事的后端仓库）。只改备份仓库：`RCJ-Ralph/livetrans-ios`、`RCJ-Ralph/livetrans-backend`。
2. **合并必须等 Ralph 明确同意。** [PR #1](https://github.com/RCJ-Ralph/livetrans-ios/pull/1) 目前不能合。
3. **向远程推送、对外发消息、花钱之前，先问 Ralph。**
4. **密码、令牌、付款、开发者账号注册都由 Ralph 本人操作，AI 不代填。** 不要让他在聊天里发送令牌。密钥只进 GitHub Secrets，由他自己填。
5. 自动化工具的仓库权限，只用只授权上述两个备份仓库的令牌，不要使用本机 `gh` 的登录令牌。
6. 一次只做一件事。Figma 是界面准绳。每次改动都对照截图，容差 0.5pt。Ralph 看到的应是已经走过查的版本。
7. 不要在文档、提交或 Issue 里写入任何密钥或令牌的值。

Ralph 原话（请保持原意，不要改软）：

- 「给它的仓库权限请用只授权这两个仓库的令牌，不要把你本机 gh 的登录令牌给它。」
- 「密码、令牌、付款、开发者账号注册都由你本人操作，AI 不代填。」
- 「不直接改同事的代码，只改备份仓库。往外部推送、发消息、花钱之前先问你。」

## 仓库与分支

| 仓库 | 用途 |
|---|---|
| `RCJ-Ralph/livetrans-ios` | iOS 客户端。本交接文档就是为这个仓库准备的。 |
| `RCJ-Ralph/livetrans-backend` | 同事 Go 后端的私有备份。后端改动只在这里做。 |
| `genanalucy/dongmeng` | 同事的原仓库。**禁止修改。** |

当前界面工作在 [PR #1](https://github.com/RCJ-Ralph/livetrans-ios/pull/1)，分支 `cursor/language-dial-f034`。第六轮最终验收（2026-11-27，head **`10d7907`**）**已通过**，正等 Ralph 明确同意后合并。不要自行点 Merge。

仓库里若还有更早的 `docs/项目交接总览.md`，与本目录并行；如有冲突，以本目录（2026-11-27）为准。那份旧文档的当前内容 **待确认**（写交接包时本机没有仓库克隆）。

## 技术栈与构建设备

- SwiftUI，项目用 XcodeGen 生成。
- CI：GitHub Actions 的 macOS 跑手，模拟器是 **iPhone 15 Pro（393×852 pt）**。截图是 **1179×2556 px（3×）**，正好对应 Figma 的 393 画板 3× 导出。
- Ralph 只有 Windows，没有 Mac，所以不能在他电脑上本地编 iOS。改动要尽量打成一批再推，因为 macOS 分钟有限（免费额度大约相当于 200 分钟 macOS 时间，GitHub 对 macOS 按 10 倍计费；剩余额度 **待确认**）。
- Bundle ID：`com.livetrans.ios`。

## CI 截图

CI 会拍主屏、转盘、欢迎页、订阅页、邮箱页等，并把截图存成 GitHub Actions artifact。验收以这些 3× 图为准，不要只用 Appetize 的串流截图做像素测量（Appetize 图不是 3×，只能看交互）。

已经踩过的坑：

- 模拟器有一度只采到 **1178** 宽，脚本把最后一列复制补成 1179。第三轮起改为原生 1179。以后检查截图时，确认内容行的末列与倒数第二列不是简单重复（纯色边除外）。
- 第三轮里，所谓的 `dial-*-en.png` 和中文图字节完全相同，CI 并没有真的切到英文。第四轮已修好。以后英文镜头必须与中文镜头 md5 不同，且外圈是 English / Ukrainian 这类英文名。
- 私有仓库的 artifact，没有下载权限的人拿不到（第二轮 Quinn 就遇到过）。有本仓库权限的人应从对应 workflow run 下载 `screenshots`（artifact 确切名字 **待确认**）。

## Appetize 预览

- 链接：https://appetize.io/app/fwvxfersxj3c52xb2hw44ipivy
- CI 按 Bundle ID `com.livetrans.ios` 复用同一个 `publicKey`，所以预览地址一般不用换。
- GitHub Actions secret 名是 `APPETIZE_API_TOKEN`（Ralph 已于 2026-11-25 自行写入，不要索取它的值）。
- 这是浏览器里的模拟器，**不能测真麦克风、耳机和真实同传**。串流点击有时会延迟 2–4 秒，不要把串流延迟当成 App 卡顿，关键手势应在 CI 的 XCUITest 里断言。
- 免费额度有限，具体剩余 **待确认**。尽量少开重复会话。

## 「跳过登录（预览）」

Ralph 没有测试账号，所以测试构建在登录页最下方有一行小字按钮「跳过登录（预览）」，点了直接进主屏。

- 只允许出现在 `DEBUG` / `PREVIEW_BYPASS` 构建里。
- 正式发布版编译时必须去掉。
- 不要把它做成生产后门，也不要在正式包里留开关。

## 验收流程（0.5pt + 走查）

历史流程是：编程改完 → Quinn（QA 测试校对）对照 Figma 量尺，并在 Appetize 上把每个按钮、每个手势走查一遍 → 列出问题内部修 → 全部通过后再交给 Ralph。Quinn 只检查、不改代码、不碰同事仓库。

交给 Claude 之后，**在交给 Ralph 之前，仍然必须完成同样的两步**（Quinn 是否继续参与 **待确认**）：

1. **量尺：** 用 CI 的 1179×2556 截图，对照 Figma 3× 导出（打开态用对齐到 393 底栏的那张）。容差 0.5pt。方法、换算和坐标见 [FIGMA-SPEC.md](FIGMA-SPEC.md)。
2. **走查：** 在 Appetize 里点每个能点的按钮、拖每个手势；中文和英文界面都要测；转盘要把 A–Z 尽量点一遍；检查文字有没有省略号、标签有没有重叠。

第一轮到第六轮的报告在 [QA/](QA/)，以 [QA/QA-REPORT-R6.md](QA/QA-REPORT-R6.md) 为转盘的最终结论。不要只看文字结论，对照报告里的逐项表。

## Figma

- 文件 key：`jL2Tdc3GnKRVijxJgqPfVc`（只读导出，不要改设计稿）。
- 怎么重新导出、怎么换算 532→393，见 [FIGMA-SPEC.md](FIGMA-SPEC.md)。
- 若使用 Figma MCP：先加载 design-to-code 相关技能；调用要串行，有配额。没有 MCP 时，用 Figma Dev Mode 手工读值和导出 3× PNG 即可。

## 建议的日常顺序

1. 从 [TODO.md](TODO.md) 取当前这一项，不要并行铺开。
2. 对照 Figma 导出值和 [FIGMA-SPEC.md](FIGMA-SPEC.md) 改代码。
3. 把改动打成一批，推到当前工作分支（推远程之前先问 Ralph，除非他已经授权继续在 PR #1 分支上推送；这一授权是否仍有效 **待确认**）。
4. 等 CI 绿，下载 3× 截图，量尺；再在 Appetize 走查。
5. 不通过就内部再修，不要先发给 Ralph。
6. 通过后再把结论和截图给他。合并等他明确点头。
