# LiveTrans iOS

LiveTrans 的 iOS 原生客户端（SwiftUI）。界面按 Figma 设计稿做，后端直接复用同事仓库 [genanalucy/dongmeng](https://github.com/genanalucy/dongmeng) 的 `cloud-api`（账户、翻译授权、历史）和 `agent`（实时翻译 WebSocket）。

先在这个仓库独立开发，做稳之后再合并进 dongmeng 仓库的 `ios/` 目录。

## 目录

```text
App/                      SwiftUI 界面、音频收发、翻译会话
  Design/Tokens.swift     设计规范颜色、液态玻璃
  Views/                  欢迎 · 登录、邮箱登录、主界面
  Audio/AudioIO.swift     麦克风收音（16 kHz PCM16）和译文播报
  TranslationController.swift  一次翻译会话的完整流程
Packages/LiveTransCore/   不依赖界面的核心逻辑，可单独测试
  AgentProtocol.swift     翻译服务 WebSocket 协议（对应安卓 AgentProtocol.kt）
  CloudAPI.swift          Cloud API 客户端（登录、令牌刷新、翻译会话、用量）
  Audio.swift             80 ms 音频分包
project.yml               XcodeGen 工程描述（工程文件由 CI 生成，不进仓库）
scripts/                  CI 编译、截图脚本
docs/                     后端接口差距等说明
```

## 没有 Mac 怎么开发

所有编译和测试都在 GitHub Actions 的 macOS 云端机器上跑（`.github/workflows/ios-ci.yml`）：

1. 推送到 `main` 或开 PR 时自动运行，也可以在 Actions 页手动点 Run workflow。
2. 先跑核心包单元测试，再生成 Xcode 工程、编译模拟器版 App。
3. 在模拟器里依次打开欢迎、邮箱登录、主界面空闲、语言转盘打开、订阅方案并截图，打包成 `screenshots` 附件，在这次运行的页面底部下载。

私有仓库的 macOS 机器按 10 倍计分钟数，额度和账单在 GitHub 账户的 Billing 页查看。

真机测试和上架需要 Apple 开发者账号，账号开通后再加 TestFlight 打包流程。

## 和后端的对接

| 功能 | 接口 | 状态 |
|---|---|---|
| 账户密码登录、令牌刷新 | `POST /api/v1/auth/login`、`/auth/refresh` | 已接 |
| 通过 Apple 登录 | `POST /api/v1/auth/apple`（后端在 RCJ-Ralph/livetrans-backend 的 `feature/apple-sign-in` 分支） | 已接，真机验证要等开发者账号 |
| App 内订阅、恢复购买 | StoreKit 2 → `POST /api/v1/purchases/apple`、`GET /api/v1/subscriptions/current`（后端在 `feature/app-store-subscriptions` 分支） | 已接，沙盒购买要等开发者账号 |
| 申请翻译会话 | `POST /api/v1/translation-sessions` | 已接 |
| 实时翻译 | `wss://<主机>/ws/translate`，子协议 `translation.v1` + `translation.jwt.<token>` | 已接 |
| 用量上报、结束会话 | `POST /api/v1/usage-records`、`/translation-sessions/{id}/end` | 已接 |
| 历史同步 | `/api/v1/history/sync/push`、`/pull` | 下一步 |

设计稿里有、后端还没有的功能见 [docs/后端接口差距.md](docs/后端接口差距.md)。

## App Store 商品

在 App Store Connect 建一个订阅群组，Max 等级高于 Pro，商品 ID 和后端 `APP_STORE_PRODUCTS` 一致：

| 商品 ID | 方案 | 价格（设计稿） |
|---|---|---|
| `com.livetrans.pro.monthly` | Pro | US$12 / 月 |
| `com.livetrans.pro.yearly` | Pro | US$120 / 年 |
| `com.livetrans.max.monthly` | Max | US$30 / 月 |
| `com.livetrans.max.yearly` | Max | US$300 / 年 |

购买时 App 把账户 ID 写进 `appAccountToken`，后端据此防止同一订阅被别的账户使用。App Store Server Notifications V2 的地址填 `https://<后端域名>/api/v1/app-store/notifications`。
