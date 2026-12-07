# 任务：存档接历史同步（数据层，交给 Grok Bot · batch4）

日期 2026-11-29。负责人：数据层 Grok Bot；存档界面由总监（Claude Code）另做。背景见 [DECISIONS.md「工作顺序」](DECISIONS.md#工作顺序2026-11-29)、[BACKEND-GAPS.md](BACKEND-GAPS.md) #9 #10 #12、后端 `cloud-api/API.md` 第 3–16 行。

## 0. 规则照旧

- 基于 `claude/face-to-face` 的最新提交（这份文件所在的提交）。交 `batch4.patch` 和 `BATCH4-REPORT.md` 到桌面 `LiveTrans_后端盘点`。
- 不推送、不开 PR、不发消息、不花钱。后端只读；`genanalucy/dongmeng` 一个字都不改。
- 不写任何令牌或密钥。拿不准的写进报告问总监，不要猜。

## 1. 目标

让「录音」成真：胶囊在**录音中**时，会话里每一句**完成的**原文和译文记下来；点「结束并保存」后写进本机存档，并同步到后端 `history/sync`。**翻译中·未录音**的句子不存（DECISIONS 2026-11-27）。

## 2. 范围（只做数据层，不做界面）

1. **Core 接口**（`Packages/LiveTransCore`，`CloudAPI`）：`historyPush(operations:)`、`historyPull(cursor:)`、`deleteHistorySession(id:idempotencyKey:)`、`patchHistoryTitle(sessionId:operationId:title:)`。字段严格照后端 `cloud-api/internal/http/history.go`（main）：
   - push：`{ operations: [{ operation_id, kind: turn.upsert | session.delete | title.patch, session_id, turn_id?, payload?(base64) }] }`，每次最多 100 条 → `{ cursors }`
   - pull：`?cursor=`，100 条一页 → `{ changes: [{ cursor, session, turn? }], next_cursor, has_more }`；cursor 原样用服务器给的
   - delete 要 `Idempotency-Key` 头；title.patch 返回 `{ cursor }`
2. **记录格式**：turn 的 `payload` 是客户端自定的明文 JSON（base64 后上传，服务器端加密）。**先查原安卓客户端用的格式**（备份仓库里如果有安卓端代码，或者后端测试里的样例），iOS 必须和它一致，两边才能互相同步。查不到就定一个带版本号的 v1（建议 `{ v, src_lang, tgt_lang, source, translation, start_ms, end_ms }`），并在报告里说明「没找到安卓格式」。title 同理。
3. **本机存档**（Core 里，纯 Swift，可在 Linux 上测）：会话 / 句子模型；存在 App 的 Application Support 里（文件即可，不引入第三方库）；一个待上传队列（每个操作带 UUID `operation_id`，失败重试，幂等）；保存 pull 的 cursor，合并远端变更（删除是最终墓碑；标题以服务器收到的顺序为准）。
4. **接到会话**（App）：`TranslationController` 在 `capsuleState == .recording` 时，把**已完成**的句子（`sourceFinal` + 对应 `translationFinal`，按 `segmentId` 配对）记进当前会话；`endAndSave()` 把这次会话写进本机存档并触发上传。现在 `endAndSave()` 等于 `stop()`，改成真的保存。面对面以后也要存，先把接口留成两个模式都能用。
5. **错误处理**：
   - 后端没开历史同步时路由是 **404**：只存本机，不报错，以后重试。
   - `409 history_limit_exceeded`（每人 1000 个会话 / 10000 句）：API.md 要求客户端此后阻止新翻译，直到删掉历史。先在 Core 里暴露这个状态，界面怎么提示由总监定。
   - 没登录 / 令牌失效：沿用 `CloudAPI` 现有的自动刷新。

## 3. 不做

存档界面、搜索、项目、分享、音频（后端没有音频存储，BACKEND-GAPS #13）。

## 4. 验收

- Core 单元测试：编码解码、队列重试与幂等、cursor 分页、墓碑合并、404 降级、409 状态。在 Linux 上全过，报告里写数量。
- App 侧改动过 `swiftc -parse`；类型检查靠 CI。
- 现有 19 个界面测试和所有截图不应变化（截图入口的控制器是空闲的）。
- 报告写清：用了哪种 payload 格式和出处、改了哪些文件、待确认问题。
