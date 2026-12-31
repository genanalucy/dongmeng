#!/usr/bin/env bash
# Asks for the address of a group bot, sends a test message to it and keeps it
# only when that arrived. The address is a secret: it is typed unseen and never
# printed. Usage: sudo set-alert-webhook.sh
set -euo pipefail
umask 077
settings="${OPS_ENV_FILE:-/etc/livetrans-ops.env}"
check="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/health-check.sh"

printf '粘贴群机器人的地址（不会显示出来），然后按回车：'
IFS= read -rs url || true
printf '\n'
url="${url//[[:space:]]/}"
[[ "$url" =~ ^https://[A-Za-z0-9._/?=\&%-]+$ ]] || { echo '这不像一个地址，什么都没改。'; exit 1; }
case "$url" in
  https://open.feishu.cn/* | https://open.larksuite.com/*) kind=feishu ;;
  https://oapi.dingtalk.com/*) kind=dingtalk ;;
  https://qyapi.weixin.qq.com/*) kind=wecom ;;
  https://hooks.slack.com/*) kind=slack ;;
  *) echo '只认识飞书、钉钉、企业微信和 Slack 的地址，什么都没改。'; exit 1 ;;
esac

if ! (set -a; . "$settings"; ALERT_WEBHOOK_KIND="$kind" ALERT_WEBHOOK_URL="$url"; set +a; exec bash "$check" --test); then
  echo '测试消息没有发出去，什么都没改。请看看机器人的安全设置：关键词要有「服务器提醒」和「测试消息」，不要选加签。'
  exit 1
fi
new="$(mktemp "$settings.XXXXXX")"
trap 'rm -f -- "$new"' EXIT
grep -vE '^ALERT_WEBHOOK_(KIND|URL)=' "$settings" >"$new" || true
printf 'ALERT_WEBHOOK_KIND=%s\nALERT_WEBHOOK_URL="%s"\n' "$kind" "$url" >>"$new"
chmod --reference="$settings" "$new"
chown --reference="$settings" "$new"
mv -f -- "$new" "$settings"
trap - EXIT
echo '好了：群里应该有一条测试消息，以后出故障会发到那里。'
