# 自动备份、故障报警、同时翻译的上限

脚本在 `scripts/ops/`。前两项装上之前什么都不会发生；第三项不设就不限制。

## 安装备份和报警

1. 放好脚本和设置：

   ```sh
   sudo install -d -m 755 /opt/dngmeng/ops && sudo install -d -m 700 /opt/dngmeng/backups/daily
   sudo install -m 755 scripts/ops/db-backup.sh scripts/ops/health-check.sh /opt/dngmeng/ops/
   sudo install -m 600 scripts/ops/ops.env.example /etc/livetrans-ops.env
   sudo install -m 644 scripts/ops/systemd/livetrans-* /etc/systemd/system/
   ```

2. 填 `/etc/livetrans-ops.env`：数据库连接、报警的群机器人地址、两个服务的真实名字。
   - 数据库账号要能读全部的表，并且有 `CREATEDB`。线上受限的 `dngmeng_cloud_api` 不行。
   - 需要 `pg_dump`、`pg_restore`、`psql`，版本不低于数据库（17）。
   - 群机器人开了「关键词」校验的话，关键词填「服务器提醒」和「测试消息」；不支持「加签」。
3. 先手动各跑一次，都成功再打开定时：

   ```sh
   sudo systemctl daemon-reload
   sudo systemctl start livetrans-backup livetrans-restore-check && journalctl -u livetrans-backup -u livetrans-restore-check -n 20 -o cat
   sudo sh -c 'set -a; . /etc/livetrans-ops.env; /opt/dngmeng/ops/health-check.sh --test'
   sudo systemctl enable --now livetrans-backup.timer livetrans-restore-check.timer livetrans-health.timer
   ```

## 备份

- 每天北京时间 03:10 备份，保留 14 天，最近 3 份永远不删。只有新备份成功了才删旧的。
- 每周一 04:10 把最新一份恢复到临时库，核对升级编号和账户数，再删掉临时库。需要多出一份数据库大小的空间。
- 备份里没有录音文件。开了 `RECORDINGS_ENABLED` 的话，`RECORDINGS_DIR` 那个文件夹要另外备份。
- 备份里没有配置文件。**`HISTORY_ROOT_KEY` 丢了，备份里的历史记录就打不开**，环境文件要另外保管。
- 存在本机的备份，整台机器坏了会一起丢。要另存一份，设 `BACKUP_PUBLIC_KEY` 和 `BACKUP_COPY_COMMAND`：先用公钥加密，再把文件交给你写的上传命令。私钥不要放在服务器上。没设公钥时会拒绝往外传。
- 上传命令在 systemd 里看不到 `/home` 和 `/root`，凭据放在 `/etc` 下面。

恢复时先恢复到新库，核对后再切：

```sh
sha256sum -c livetrans-<时间>.dump.sha256
createdb livetrans_restored && pg_restore --exit-on-error -d livetrans_restored livetrans-<时间>.dump
```

切换之前，在新库里把历史的变更编号往后跳一大段，否则手机记得的编号比库里大，会一直拉不到别的手机的新内容：

```sql
SELECT setval(pg_get_serial_sequence('history_changes', 'cursor'), (SELECT COALESCE(max(cursor), 0) FROM history_changes) + 1000000000);
```

备份之后才上传的句子，手机以为已经传过，不会再传。它们只留在那台手机上，退出登录就没有了。

切换之后，备份以后用过 App 的人基本都要重新登录一次：手机的登录凭证每次续期都会换，新的那个不在备份里。iOS 遇到登录过期会留着手机里的记录和录音，用同一个账户重新登录就能接着用，**不要让用户点「退出登录」**。备份以后才注册的账户没有了，要重新注册；那算新账户，iOS 会先清掉手机里原来的记录。

## 报警

每分钟检查一次。同一个问题连续两次才发，之后每 6 小时提醒一次，恢复时再说一声。

| 检查什么 | 什么时候报 |
| --- | --- |
| Cloud `/readyz`、Agent `/api/health`、公网地址（可选） | 访问不到 |
| Cloud 的 5xx、Agent 的翻译错误 | 5 分钟内 10 次 |
| 翻译人数到上限、千问的连接次数用完 | 5 分钟内有 1 次 |
| 两个服务的语言名单 | 不一样。App 会列出开始不了的语言，把 `LIVETRANS_SPEECH_LANGUAGES` 填成一样的再重启 |
| 硬盘、内存 | 用了 80%、90% |
| 备份 | 失败，或者超过 26 小时没有新的 |
| 恢复检查 | 失败，或者超过 8 天没查 |

消息里没有用户内容、密钥和地址。整台服务器死机时它自己发不出消息，要靠外面的服务：设 `HEARTBEAT_URL`，那边一段时间没收到就会通知。

## 同时翻译的上限

Agent 的环境变量 `TRANSLATION_MAX_ACTIVE`：最多几台设备同时翻译。不设或 `0` 就是不限制。

- 满了只挡新来的，返回 `SERVER_BUSY` 和「使用的人太多，请稍后再试」。现在的 iOS 和安卓会直接显示这句话。
- 正在用的人不受影响：说完一句、断线重连，位子保留 30 秒。
- 每次占位都有日志 `event=seat_taken active=<现在几台>`，上线后先看实际最多几台，再定数字。

## 千问每分钟的连接次数

[官方限流表](https://help.aliyun.com/zh/model-studio/rate-limit)（2026-12-27 查看）：`qwen3.8-livetranslate-flash-realtime` 每分钟 10 次、100,000 Token，整个主账号合计。每新建一次连接算一次，同一连接里多轮不重复算，重连算新的一次。

- 面对面每句话都新建一次连接，单向翻译整场一次。所以**几组人同时面对面，就可能先碰到这个限制**，而不是上面的人数上限。
- 碰到时返回 `QWEN_RATE_LIMITED` 和同一句「使用的人太多，请稍后再试」，一般一分钟内恢复。
- 充值不会提高它，要找阿里云的商务经理申请。我们账号实际是多少，在百炼控制台看（待确认）。

看过去一天里连接最多的几分钟：

```sh
journalctl -u translator-agent --since "1 day ago" -o short-iso \
  | grep 'event=start_received' | cut -c1-16 | sort | uniq -c | sort -rn | head
```

## 每个人每秒能发多少请求

`RATE_LIMIT_RPS`（默认 10）和 `RATE_LIMIT_BURST`（默认 20），超过回 429 `rate_limited`。登录过的按账户算，没登录的（登录、注册、语言列表等）按公网地址算。以前全部按地址算，同一个 Wi-Fi 下几个人同时打开 App 就会有人被拒。

登录过的账户超了不马上拒：先排队，最多等 1 秒，要等更久才回 429。换新手机时要一页一页把历史拉回来，1 万句是 100 页，网快的话会超过每秒 10 次；以前拉到一半就被拒，手机上只有一部分历史，还显示「云端服务暂不可用」。没登录的请求不排队，超了照旧马上拒。
