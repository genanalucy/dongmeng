# Agent：重启和翻译耗时

## 重启时正在进行的翻译

收到 `SIGTERM`（`systemctl restart` 就是发这个）后，Agent 按顺序做：

1. 关掉端口，不再接新的翻译。
2. 等 6 秒，让面对面的短句自己说完。
3. 还在说的，翻完当前这句，发 `SERVICE_RESTARTING` 并断开。iOS 会自动重连，从没译完的那句接着翻；安卓会显示出错，需要重新开始。
4. 最多等 15 秒，到点强制结束，进程退出。

- 没有人在翻译时立刻退出。
- 等待期间新的翻译开不了，所以更新尽量挑人少的时候。15 秒的上限不要调大：iOS 重连只试 20 秒。
- systemd 的 `TimeoutStopSec` 不要小于 20 秒（默认 90 秒，不用改）。用 Docker 的话要设 `stop_grace_period: 20s`，它默认 10 秒就强制结束。
- 停止时日志里有一行 `event=drained`：`translations` 是当时有几个翻译，`all_finished` 是有没有都等到。

## Cloud 重启时正在处理的请求

收到 `SIGTERM` 后不再接新请求，正在处理的做完再退出，最多等 3 秒（`SHUTDOWN_TIMEOUT`），到点才取消，App 会自己重传。不要调大：Cloud 停着超过 2 秒，正在进行的翻译都会断开重连一次。日志有一行 `cloud-api finished its requests`。用 Docker 的话同样设 `stop_grace_period: 20s`。

## 翻译有多快

每翻完一句，日志多一行 `event=translation_timing`，单位都是毫秒，不含说话内容：

| 字段 | 从什么时候 | 到什么时候 |
| --- | --- | --- |
| `start_to_ready_ms` | App 请求开始 | 翻译引擎准备好（每次连接一行） |
| `finish_to_text_done_ms` | 松开话筒 | 整句译文出完 |
| `finish_to_voice_ms` | 松开话筒 | 开始出声音。负数表示还没松开就已经在播了 |
| `heard_to_text_ms` | 识别出第一个字 | 第一段译文 |
| `heard_to_voice_ms` | 识别出第一个字 | 开始出声音 |
| `source_done_to_text_done_ms` | 原文识别完 | 整句译文出完 |

- 面对面看两个 `finish_` 开头的，单向翻译看两个 `heard_` 开头的。没量到的字段不写。
- 只算到服务器把结果发出去为止，不含手机到服务器的网络时间。

看最近一天的中位数和最慢的 5%（服务名按实际的改）：

```sh
journalctl -u translator-agent --since "1 day ago" -o cat \
  | grep -o 'heard_to_voice_ms=-\?[0-9]*' | cut -d= -f2 | sort -n \
  | awk '{v[NR]=$1} END {if (NR) print "句数", NR, "中位数", v[int((NR+1)/2)], "最慢5%", v[int(NR*0.95+0.5)]}'
```

## 千问断开时看什么

| 日志 `event` | 意思 | 要不要管 |
| --- | --- | --- |
| `ast_provider_renewed` | 连着约 60 秒的声音里没听出一句话（吵、放音乐），千问断开了，翻译服务自己换了一条新连接，App 不知道 | 不用。很多的话，说明有人在很吵的地方开着翻译 |
| `provider_refused` | 开始翻译时千问拒绝了，`upstream_code` 是千问给的错误码 | 要。例如 `AccessDenied.Unpurchased` 是模型没开通 |
| `ast_error` 带 `upstream_code` | 翻译中途千问报错 | 偶尔一次不用，App 会自己接回来；一直有就查这个码 |

- `upstream_code` 只写错误码本身，不写千问的说明文字，也不发给 App。
- 换新连接时，最后 4 秒的声音会再送一次，免得刚开口的那句丢了。新连接 8 秒内接不上，就照旧告诉 App，由 App 重连。
- 每换一次，算千问的一次新连接（每分钟新开连接有上限）。

## 千问实际用了多少

每次翻译结束，日志多一行 `event=provider_usage`，数字是千问自己报的，可以直接和账单对：

| 字段 | 意思 |
| --- | --- |
| `audio_seconds` | App 送来的声音，秒 |
| `connections` | 新开了几条千问连接，平时是 1；打开 `QWEN_KEEP_CONNECTIONS` 后，接着用上一句的是 0 |
| `audio_in_tokens` | 听进去的声音 |
| `audio_out_tokens` | 念出来的译文 |
| `text_out_tokens` | 译文的文字 |

算最近一天，平均每分钟声音用多少（服务名按实际的改）：

```sh
journalctl -u translator-agent --since "1 day ago" -o cat | grep event=provider_usage \
  | awk '{for (i=1; i<=NF; i++) {split($i, p, "="); v[p[1]] += p[2]}} END {m = v["audio_seconds"] / 60; if (m) printf "分钟 %.1f，每分钟：听 %.0f，念 %.0f，文字 %.0f\n", m, v["audio_in_tokens"]/m, v["audio_out_tokens"]/m, v["text_out_tokens"]/m}'
```

- 说到一半断开的句子，千问还没来得及报，不在里面，所以会比账单略少。
