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
