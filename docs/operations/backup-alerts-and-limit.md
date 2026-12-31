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
| 公网地址的证书 | 不到 14 天就过期。Caddy 平时提前约一个月自动续，走到这一步说明一直没续上，看 `journalctl -u caddy` |
| Cloud 的 5xx、Agent 的翻译错误 | 5 分钟内 10 次 |
| 翻译全都失败 | 15 分钟内失败 3 次，中间一句都没翻出来。用的人少时凑不满上面的 10 次，靠这条。有人翻成功一句才算恢复 |
| 翻译人数到上限、千问的连接次数用完 | 5 分钟内有 1 次 |
| 两个服务的语言名单 | 不一样。App 会列出开始不了的语言，把 `LIVETRANS_SPEECH_LANGUAGES` 填成一样的再重启 |
| 硬盘、内存 | 用了 80%、90% |
| 备份 | 失败，或者超过 26 小时没有新的 |
| 恢复检查 | 失败，或者超过 8 天没查 |

消息里没有用户内容、密钥和地址。整台服务器死机时它自己发不出消息，要靠外面的服务：设 `HEARTBEAT_URL`，那边一段时间没收到就会通知。

## 以后换群机器人

`sudo /opt/dngmeng/ops/set-alert-webhook.sh`（和 `health-check.sh` 放在一起），粘贴地址回车。它自己认出是飞书、钉钉、企业微信还是 Slack，先发一条测试消息，发得出去才保存。地址不会显示出来，也不会进命令记录。

## 查「谁连不上、为什么」

Cloud 每个请求一行日志，Agent 每次开始翻译有一行 `event=seat_taken`，都写了是哪个 App：

| 字段 | 内容 |
| --- | --- |
| `client` | `ios`、`android`、`web`、`other` |
| `app_version`、`os` | App 自己在 `User-Agent` 里报的版本和系统；没报就没有 |
| `code` | 回给 App 的错误（只在出错时有） |
| `reason` | 登录被拒的真正原因：`wrong_password` 密码不对、`no_account` 没有这个账户、`no_such_name` 填的不是邮箱、手机号或用户名。只进日志，App 收到的还是同一句 |

App 请把 `User-Agent` 设成 `LiveTrans/<版本> (iOS 26.1)` 或 `LiveTrans/<版本> (Android 15)`。日志里没有账户、地址、机型和填写的内容。

```sh
journalctl -u cloud-api --since "1 hour ago" -o cat | grep '"route":"/api/v1/auth/login"'
```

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

### 让同一场对话共用连接（`QWEN_KEEP_CONNECTIONS`，默认关）

Agent 的环境变量，设成 `true` 才打开，不设或 `false` 和以前一样。打开后：

- **平时还是每句一条新连接**，和以前完全一样。一分钟内已经开了 3 条，才开始共用：同一次授权（session）、同一个目标语言的下一句，接着用上一句的连接。
- 不同的人、不同的授权绝不共用。闲着 60 秒就关。前一句还没翻完、下一句又是同一方向，就再开一条。
- 共用时，一句结束不发 `session.finish`，改成补 1.2 秒静音，让千问自己断句；听到的每一段都有原文和译文了才算完。拿不准（没听到人声、3 秒没动静）就照旧发 `session.finish`，这条连接不再留。
- 上一句的内容晚到，绝不会显示到下一句里：这条连接马上关掉，App 收到 `QWEN_CONNECTION_CLOSED`。iOS 会自动换新连接重发这一句；安卓现在不会，要用户再说一次。

2026-12-31 用真千问试过（两边快速轮流 20 句，37 秒，新开 8 条，全部译对）：

- 补静音能让它断句；`audio_start_ms` 从整条连接的第一段声音算起；停 1.2 秒、2 秒后很短的尾巴都报得出来；隔 40 秒再说照样认。
- 每句开头，千问先报 `conversation.item.created` 说的是原话本身，`role` 也是 `assistant`，接在上一句译文后面。不能当成上一句晚到的译文。
- **接着用的连接上，偶尔会回一条空的原文和译文**（多半是很短、刚说过的话），`session.finish` 也补不出来，那几个字还会混进下一次回答。所以平时不共用；遇到空的就断开，让 App 重发。

看有没有用上：日志 `event=provider_usage` 里的 `connections`，接着用的那一句是 `0`。

看过去一天里连接最多的几分钟（打开共用后，这个数是按了几次，不再等于新建了几条）：

```sh
journalctl -u translator-agent --since "1 day ago" -o short-iso \
  | grep 'event=start_received' | cut -c1-16 | sort | uniq -c | sort -rn | head
```

## 每个人每秒能发多少请求

`RATE_LIMIT_RPS`（默认 10）和 `RATE_LIMIT_BURST`（默认 20），超过回 429 `rate_limited`。登录过的按账户算，没登录的（登录、注册、语言列表等）按公网地址算。以前全部按地址算，同一个 Wi-Fi 下几个人同时打开 App 就会有人被拒。

登录过的账户超了不马上拒：先排队，最多等 1 秒，要等更久才回 429。换新手机时要一页一页把历史拉回来，1 万句是 100 页，网快的话会超过每秒 10 次；以前拉到一半就被拒，手机上只有一部分历史，还显示「云端服务暂不可用」。没登录的请求不排队，超了照旧马上拒。

IPv6 按整个 `/64` 网段算一个来访者，一户人家或一台手机分到的就是这么一段。服务器最多同时记 1 万个来访者；次数已经恢复满的（一般两秒）会先清掉。以前要占 10 分钟，10 分钟内来的人超过 1 万，后面新来的全会被拒。
