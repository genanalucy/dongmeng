# LiveTrans 交接文档

- 日期：2026-11-27（布里斯班，AEST，UTC+10）
- 读者：Ralph（项目负责人，只有 Windows，没有 Mac，也还没有 Apple 开发者账号），以及之后只从 GitHub 仓库 `RCJ-Ralph/livetrans-ios` 接手的人（包括 Claude）
- 本文写在仓库里，不依赖 Lisa 的本机磁盘。Lisa 本机路径只在[附录 A](#附录-a把-lisa-本机副本对照（不在本仓库）)列出。

配套文件：

| 文件 | 内容 |
|---|---|
| [TODO.md](TODO.md) | 按顺序的待办和验收标准 |
| [DECISIONS.md](DECISIONS.md) | 已定设计决定（含日期） |
| [FIGMA-SPEC.md](FIGMA-SPEC.md) | Figma 坐标、颜色、换算和量尺方法 |
| [WORKFLOW.md](WORKFLOW.md) | CI、Appetize、跳过登录、验收流程与硬性规则 |
| [TASK-face-to-face.md](TASK-face-to-face.md) | 面对面模式的任务交接：进度、验证结果、下一步 |
| [STATUS-CAPSULE-SPEC.md](STATUS-CAPSULE-SPEC.md) | 状态胶囊规格（Grok Bot 整理）和量尺结果 |
| [BACKEND-GAPS.md](BACKEND-GAPS.md) | 后端补齐盘点（2026-11-27）：每个页面要哪些接口、后端和前端现状、优先级、要同事配合的事 |
| [QA/](QA/) | Quinn 第一轮到第六轮验收原文 |
| [evidence/](evidence/) | 第六轮 App 截图与 Figma 3× 对照图（均小于 300KB） |
| [../../../CLAUDE.md](../../../CLAUDE.md) | 仓库根目录的简短须知 |

**当前状态：** [PR #1](https://github.com/RCJ-Ralph/livetrans-ios/pull/1)（分支 `cursor/language-dial-f034`，head `10d7907`）已通过第六轮验收，**正等 Ralph 明确同意后合并。** 不要自行点 Merge。

---

## 1. 项目概览

LiveTrans 是一款 iOS 实时同传 App：通过耳机做现场口译。界面用 SwiftUI 写，后端复用同事的 Go 服务。

| 仓库 | 用途 |
|---|---|
| [`RCJ-Ralph/livetrans-ios`](https://github.com/RCJ-Ralph/livetrans-ios) | iOS 客户端。本交接包就是为这个仓库准备的。 |
| `RCJ-Ralph/livetrans-backend` | 同事 Go 后端的私有备份。后端改动只在这里做。 |
| `genanalucy/dongmeng` | 同事的原仓库。**禁止修改。** |

技术栈与预览：

- SwiftUI，项目用 XcodeGen 生成。
- CI：GitHub Actions 的 macOS 跑手，模拟器是 **iPhone 15 Pro（393×852 pt）**。截图 **1179×2556 px（3×）**，与 Figma 393 画板的 3× 导出一致。
- 在线预览（浏览器模拟器）：https://appetize.io/app/fwvxfersxj3c52xb2hw44ipivy 。CI 按 Bundle ID `com.livetrans.ios` 复用同一个 Appetize `publicKey`，预览地址一般不用换。
- 设计稿 Figma 文件 key：`jL2Tdc3GnKRVijxJgqPfVc`（只读）。关键画板：主屏空闲 `466:31136`（393×852）、转盘打开 `21:15142`（532×1160）、底栏实例 `528:33931`、转盘叠加 `176:9082`。完整节点表见 [FIGMA-SPEC.md](FIGMA-SPEC.md)。
- Bundle ID：`com.livetrans.ios`。

Ralph 只有 Windows，没有 Mac，所以 iOS 不能在他电脑上本地编译，只能走云端 CI，再在 Appetize 里点。Appetize 测不了真麦克风、耳机和真实同传；要上真机，需要 Ralph 自己注册 Apple 开发者账号。

仓库里若还有更早的 `docs/项目交接总览.md`，与本目录并行；如有冲突，以本目录（2026-11-27）为准。那份旧文档的当前内容 **待确认**。

## 2. 团队与流程

历史上由 **Lisa**（档案名 Lisa @Chef of BackEnd）做统筹，也是和 Ralph 沟通的单一接口。改代码的是 Cursor 云端助手（标识 `bc-d5e92256`），工作分支 `cursor/language-dial-f034`。2026-11-26，应 Ralph 要求增加了 **Quinn @QA 测试校对**：每个构建先由 Quinn 对照 Figma 做 0.5pt 量尺，并在 Appetize 上把按钮和手势走查一遍，通过后再交给 Ralph。Quinn 只检查，不改代码，也不碰同事仓库。

现在这份文档是为把整个项目交给 Claude（以及任何只拿得到本仓库的人）准备的。交给 Ralph 看之前，仍然必须完成同样的两步验收。Quinn 是否继续参与 **待确认**。

固定规则：

- **一次只做一件事。**
- Figma 是界面的唯一准绳；每次改动都对照截图，容差 0.5pt。
- **合并 PR 必须等 Ralph 明确同意。**
- 向远程推送、对外发消息、花钱之前，先问 Ralph。
- 只改备份仓库，禁止改 `genanalucy/dongmeng`。

细节见 [WORKFLOW.md](WORKFLOW.md)。

## 3. 安全规则

请保持原意，不要改软。Ralph 原话：

- 「给它的仓库权限请用只授权这两个仓库的令牌，不要把你本机 gh 的登录令牌给它。」
- 「密码、令牌、付款、开发者账号注册都由你本人操作，AI 不代填。」
- 「不直接改同事的代码，只改备份仓库。往外部推送、发消息、花钱之前先问你。」

补充（同样必须遵守）：

- 不要让 Ralph 在聊天里发送令牌。密钥只进 GitHub Secrets，由他自己填。已经写入的 secret 名包括 `APPETIZE_API_TOKEN`（2026-11-25 由 Ralph 自行添加）。不要索取或记录它的值。
- 不要在文档、提交或 Issue 里写入任何密钥或令牌的值。
- 「跳过登录（预览）」不是生产后门，只允许出现在 `DEBUG` / `PREVIEW_BYPASS` 测试构建里，正式发布版编译时必须去掉。

## 4. PR #1 语言转盘现状

[PR #1](https://github.com/RCJ-Ralph/livetrans-ios/pull/1) 做的是主屏语言转盘的像素级复刻，以及为了能在 Appetize 上测主屏而加的测试版入口。里面还包括：转盘拖动和点击、交换键、模式键、语言胶囊完整显示、主屏标志改回橙色、中英文字母环规则等。欢迎页、订阅页、邮箱页的像素偏差不在本 PR 的修复范围内，已记入后续待办。

**第六轮（2026-11-27，head `10d7907`）已通过**，正等 Ralph 同意合并。对照图：

| App（CI v9） | Figma |
|---|---|
| [evidence/app-v9-main-idle.png](evidence/app-v9-main-idle.png) | [evidence/figma-466-31136@3x.png](evidence/figma-466-31136@3x.png) |
| [evidence/app-v9-dial-open.png](evidence/app-v9-dial-open.png) | [evidence/figma-21-15142-aligned-to-393@3x.png](evidence/figma-21-15142-aligned-to-393@3x.png) |

2026-11-27，云端助手在第五轮之后的修复中途出过错、停过一次，随后被重新拉起，最终提交为 `10d7907`，并由 Quinn 做了交接前的最终验收（第六轮）。

### 验收轮次

| 轮次 | 时间（AEST） | Head / 构建 | 结论 | 主要修好或暴露的问题 |
|---|---|---|---|---|
| 第 1 轮 | 2026-11-26 11:35 | v5 | 未完全通过 | 拖动、点语言名、月付/年付、标志橙色通过。点字母不可靠，交换结果不确定。欢迎/订阅/邮箱页有大量偏差（当时不在本批范围）。 |
| 第 2 轮 | 2026-11-26 11:55 | `e25e90c`（run 27） | 未通过 | 点字母、交换、文件夹通过。仍有：外圈语言名重叠；乌克兰语被改到 U，应回到拼音 W；麦克风被拒后问候语消失。 |
| 第 3 轮 | 2026-11-26 12:45 | `8112d08` | 未通过 | 乌克兰语回到 W；被拒后问候语仍在；颜色和几何通过；截图改为原生 1179 宽。新问题：语言代码胶囊出现省略号；交换后打开转盘外圈重叠；Night owl 行偏左；菜单高光画成均匀描边；所谓英文截图其实还是中文。 |
| 第 4 轮 | 2026-11-26 13:21 | `fb9e06b` | 按 0.5pt 仍未通过，但无阻断、无严重问题 | 胶囊无省略号；交换后不重叠；Night owl 居中；英文全名完整。仍有部分标签超差；菜单高光方向已对、形态未完全对齐。并提出英文字母环怎么排的设计问题。 |
| 第 5 轮 | 2026-11-26 13:45 | `8498515` | 未通过 | 菜单高光结构通过；关掉菜单后问候语仍在；标签中心全部 ≤0.5pt；中英文选中字母芯片都对。未过：英文外圈仍按拼音排；点 S 选中了 Swedish；空字母点按有误；3 个标签宽或高超 0.67pt。 |
| 第 6 轮 | 2026-11-27 | **`10d7907`** | **通过** | 上面四项全部通过。英文外圈按英文名字母序；S→Spanish、G→German、H→Hindi；空字母行为符合规则；3 枚标签偏差 ≤0.33pt。回归全部通过（几何最大偏差 0.35pt）。 |

各轮原文在 [QA/](QA/)。

### 第六轮已通过的要点

- 英文界面外圈按英文名字母序，字母与语言对齐（CI：E/U/H/G/S；Appetize 抽查 G/H/J/L/M）。中文界面保持拼音序。
- 一个字母对应多种语言时，选字母序第一个：S→Spanish(ESP)，G→German(DEU)，H→Hindi(IND)。
- 空字母：选中 Malay(M) 时点 O → P(Polish)；点 N 两次无变化（最近的有语言字母就是已选中的 M）。
- 先前超差的 3 枚标签：−25° 36.67×24.33、−12° 37.33×17.33、+12° 39.00×19.00，偏差全部 ≤0.33pt。
- 回归：胶囊无省略号；交换后无重叠（最小间隙 13.92pt）；Night owl 中心 196.50；关掉菜单后问候语仍在；颜色 `#F9804F` / `#C3C2B7`；几何最大偏差 0.35pt。

更早已经稳住、并在后续轮次回归通过的还有：转盘拖动、点语言名、模式键、交换键、文件夹/存档、跳过登录、月付/年付切换、麦克风被拒后问候语仍在。

### 非阻断遗留（不挡住合并）

见 [TODO.md](TODO.md)「非阻断收尾」：

- 菜单高光峰值亮度 170，Figma 为 177，弧长略短。
- 建议补一个带日志的 CI 测试覆盖空字母点按，包括「距离相等时选后面那个字母」。
- S 只在 CI 截图里验证过，Appetize 未实点。
- 欢迎页仍是中文，属于本 PR 范围外，留到后续页面工作。

## 5. 已定设计决定

完整条目和日期见 [DECISIONS.md](DECISIONS.md)。这里只列现行结论：

| 主题 | 决定 |
|---|---|
| 复刻标准 | 按 Figma 像素级复刻，容差 0.5pt。禁止目测估算。 |
| 颜色 | 2026-11-25 曾规定「只留录音点一处」橙色，标志和模式环为 `#C3C2B7`。2026-11-26 Ralph 把 **标志改回橙色 `#F9804F`**，**选中模式环仍为 `#C3C2B7`**。录音点填充 `#FFA27D`、描边 `#F9804F`。转盘打开时，指针和目标侧胶囊描边仍按 Figma 用橙色。 |
| 字母环 | 跟随界面语言：中文界面按拼音首字母，英文界面按英文名首字母。 |
| 语言标签 | 跟随设备语言。 |
| 点字母 | 一个字母下有多种语言时，选字母序的第一个（如 S → Spanish）。 |
| 空字母 | 跳到最近的、下面有语言的字母；若就是当前选中的，保持不动；距离相等时选后面那个。 |
| 文字 | 语言名和胶囊必须完整显示，禁止省略号；宽度按文字变，左右留白跟 Figma。 |
| 跳过登录 | 只有 `DEBUG` / `PREVIEW_BYPASS` 构建才有「跳过登录（预览）」；正式版编译时去掉。 |

## 6. 技术要点与踩坑

更完整的坐标、换算和复测步骤见 [FIGMA-SPEC.md](FIGMA-SPEC.md) 和 [WORKFLOW.md](WORKFLOW.md)。

**算了两次缩放。** 这是早期转盘对不齐的根因。393 画板里，底栏（y ≥ 593）已经乘过 393/532 = 0.738722；菜单键和问候行是 393 的原生尺寸。App 曾经对转盘圆又乘了一次，半径变成约 170 而不是 230.48，圆心大约偏上 60pt，角凹槽还被错误地做成和按键同心。正确做法：直接用 [393] 原值；只有 532 稿才用一次公式 `x393 = x532 × 0.738722`，`y393 = y532 × 0.738722 − 4.626`。早期一份 token 说明曾建议用 532 未缩放的 88pt 录音键在 393 上重排——主屏底栏不要再走那条路。

**用 Figma Dev Mode 导出再量尺。** 不要靠目测改几何。导出 3× PNG（393 画板为 1179×2556），打开态的 532 稿要先对齐到 393 底栏再比。沿弧的语言名可能导出不了，从渲染图上量。Figma 在 `21:15142` 里把 CHN 画了两遍，App 只画一次。这两块画板没有模糊效果。量尺方法：在 3 px/pt 的图上取包围盒、拟合圆、用极坐标看外圈标签，容差 0.5pt。

**CI 截图。** 存在 GitHub Actions artifact 里。必须是原生 1179 宽（曾经用复制最后一列的方式从 1178 补宽，第三轮已改掉）。英文镜头必须真的切到英文（第三轮的 `-en` 图和中文图字节相同，第四轮已改掉）。

**Shell / CI 里的全角逗号。** 曾经有脚本因为用了中文全角逗号 `，`（U+FF0C），而不是 ASCII 逗号 `,`，导致 bash 出错。CI 和 shell 脚本里只用 ASCII 标点。具体是哪一个文件触发的，**待确认**。

**Appetize 免费额度有限**，剩余量 **待确认**，尽量少开重复会话。串流点击有时会延迟 2–4 秒，不要把它当成 App 卡顿；关键手势应在 CI 测试里断言。它只是模拟器，测不了真机音频。

**macOS CI 分钟有限。** 免费额度大约相当于 200 分钟 macOS 时间（GitHub 对 macOS 按 10 倍计费）。改动尽量打成一批再推。剩余额度 **待确认**。

## 7. 待办（按顺序）

完整验收标准和画板编号见 [TODO.md](TODO.md)。顺序如下：

1. **等 Ralph 明确同意后，再合并 PR #1。** 第六轮已通过。不要自行合并。
2. 非阻断收尾（不挡合并）：菜单高光略暗；为空字母点按补带日志的 CI 测试（含距离相等选后面那个）；在 Appetize 上补点 S；欢迎页英文界面留到后面做。
3. 主屏其余部分，一次一块：面对面模式、状态胶囊、录音呼吸动画、侧边菜单、历史刻度条。
4. 欢迎页、订阅页、邮箱验证码页（邮箱页需要后端接口，接口路径 **待确认**）。第一轮已记下这些页的偏差。
5. 后端事项只在 `RCJ-Ralph/livetrans-backend` 上做。
6. Apple 开发者账号由 Ralph 本人注册（每年 99 美元，约 149 澳元），以便 TestFlight 上真机。AI 不代填、不代付。
7. 隐私政策文稿：曾经提出可以代写，Ralph 尚未答复，**不要主动开始**。

Ralph 还需和同事确认：对外名称是 LiveTrans 还是译路随行；后端 Apple 登录和订阅分支何时部署；`dongmeng` 目前公开是不是有意的。

## 8. 文件位置索引

仓库内（提交后，相对仓库根目录）：

| 路径 | 内容 |
|---|---|
| `CLAUDE.md` | 根目录须知和硬性规则 |
| `docs/handoff/README.md` | 本文件 |
| `docs/handoff/TODO.md` | 待办与验收标准 |
| `docs/handoff/DECISIONS.md` | 已定设计决定 |
| `docs/handoff/FIGMA-SPEC.md` | Figma 规格与量尺方法 |
| `docs/handoff/WORKFLOW.md` | 工程流程与安全规则 |
| `docs/handoff/QA/QA-REPORT-R1.md` … `R6.md` | 六轮验收原文 |
| `docs/handoff/evidence/app-v9-main-idle.png` | 第六轮主屏空闲截图 |
| `docs/handoff/evidence/app-v9-dial-open.png` | 第六轮转盘打开截图 |
| `docs/handoff/evidence/figma-466-31136@3x.png` | Figma 主屏空闲 3× |
| `docs/handoff/evidence/figma-21-15142-aligned-to-393@3x.png` | Figma 转盘打开稿，已对齐到 393 底栏 |
| `App/Design/FigmaIcons.swift` | Lucide 图标（ISC 许可） |
| `docs/项目交接总览.md` | 更早的交接稿（如仍在仓库中；以本目录为准），内容 **待确认** |

外部：

| 位置 | 内容 |
|---|---|
| https://github.com/RCJ-Ralph/livetrans-ios/pull/1 | PR #1，分支 `cursor/language-dial-f034`，验收通过的 head 为 `10d7907` |
| https://appetize.io/app/fwvxfersxj3c52xb2hw44ipivy | 浏览器预览 |
| Figma `jL2Tdc3GnKRVijxJgqPfVc` | 设计稿 |

---

## 附录 A：Lisa 本机副本对照（不在本仓库）

下面这些路径只存在于 Lisa 的工作机，克隆本仓库的人看不到。需要历史截图或原始导出时，向 Ralph / Lisa 索取，或从对应 GitHub Actions artifact 重新下载。

| 本机路径 | 对应什么 |
|---|---|
| `/workspace/livetrans/figma-code/SPEC.md`、`MEASURE.md` | 本文 [FIGMA-SPEC.md](FIGMA-SPEC.md) 的原稿。`MEASURE.md` 记录的是 **v3** 的偏差，用来说明两次缩放，不是当前尺寸。 |
| `/workspace/livetrans/figma-code/466-31136/`、`21-15142/` | Dev Mode 导出（tsx、资源 SVG、3× 渲染图）。3× 主图已拷贝到 `docs/handoff/evidence/`。 |
| `/workspace/livetrans/figma-code.tar.gz`、`/workspace/livetrans/figma-main/` | 完整导出包，以及更早的画板说明（含 token、动效、其它页面节点）。 |
| `/workspace/livetrans/ci-pr1/v4/` … 根目录的 v2/v3/v4 图 | 早期几何修复对照图。 |
| `/workspace/livetrans/ci-pr1/v5/` … `v8/` | 第 1–5 轮当时的 CI 截图（注意：QA 文件夹编号和 CI 文件夹编号不是一一对应，见下表）。 |
| `/workspace/livetrans/ci-pr1/v9/` | **第六轮** CI 截图（head `10d7907`）。主屏空闲和转盘打开已拷贝到 `evidence/`。订阅页大图超过 300KB，未纳入本仓库。 |
| `/workspace/qa/pr1-v5/` … `pr1-v10/` | Quinn 各轮证据（量尺图、Appetize 截图、部分 `REPORT.md`）。文字报告已拷贝到 `docs/handoff/QA/`。 |
| `/workspace/livetrans/LiveTrans_待办清单.md` | Ralph 本人要做的账号和上架事项，主要内容已并入 [TODO.md](TODO.md)。 |
| `/workspace/livetrans/handoff/repo/` | 本交接包在 Lisa 本机上的组装目录，对应提交进仓库后的根目录。 |

QA 轮次与本机目录对照：

| 轮次 | QA 报告本机目录 | 当时使用的 CI 截图目录 | Head |
|---|---|---|---|
| R1 | `/workspace/qa/pr1-v5/` | CI v5 | （v5 构建） |
| R2 | `/workspace/qa/pr1-v6/` | 当时 artifact 下载受限，部分数字来自日志 | `e25e90c` |
| R3 | `/workspace/qa/pr1-v7/` | 报告写明使用已修好宽度的截图 | `8112d08` |
| R4 | `/workspace/qa/pr1-v8/` | `/workspace/livetrans/ci-pr1/v7/` | `fb9e06b` |
| R5 | `/workspace/qa/pr1-v9/` | `/workspace/livetrans/ci-pr1/v8/` | `8498515` |
| R6 | `/workspace/qa/pr1-v10/` | `/workspace/livetrans/ci-pr1/v9/` | `10d7907` |

## 附录 B：待确认事项

写本文时无法从仓库或验收报告里核实的事实，不要当作已定：

- 仓库里更早的 `docs/项目交接总览.md` 现在是否还在、内容和本目录有无冲突。
- GitHub Actions macOS 分钟和 Appetize 免费额度还剩多少；artifact 的准确名字。
- 全角逗号那次 bash 故障具体发生在哪个脚本。
- 是否仍可在未逐次询问的情况下，向 PR #1 分支推送（合并本身必须先问）。
- 交给 Claude 之后，Quinn 是否继续做验收。
- 欢迎页登录按钮以 2026-11-25 的 44pt 组件为准，还是以 Figma 的 60pt 为准。
- 邮箱验证码后端接口的具体路径；App Store 通知里的后端域名。
- iOS 对外名称（LiveTrans 还是译路随行）；同事后端分支的部署时间；`dongmeng` 公开是否有意。
- 隐私政策文稿是否要写：提议仍未得到答复。
