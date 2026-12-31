#!/usr/bin/env bash
# Looks after the server once a minute and sends a message when something is
# wrong, again every few hours while it lasts, and once when it is over.
# Usage: health-check.sh [--test]
# Settings come from the environment: see ops.env.example.
set -uo pipefail
umask 077
export LC_ALL=C.UTF-8

state="${HEALTH_STATE_DIR:-/var/lib/livetrans-health}"
name="${HEALTH_SERVER_NAME:-LiveTrans}"
remind=$((${HEALTH_REMIND_HOURS:-6} * 3600))
now="$(date -u +%s)"
declare -A problems=()

# post URL [JSON]: the address may contain a secret, so it is not an argument
# that other users of the server could see.
post() {
  local options=(--silent --show-error --fail --max-time 10)
  [[ $# -lt 2 ]] || options+=(--header 'Content-Type: application/json' --data-binary "$2")
  printf 'url = "%s"\n' "$1" | curl "${options[@]}" --config -
}

send() {
  local text="$1" body answer
  text="${text//\\/\\\\}"
  text="${text//\"/\\\"}"
  text="${text//$'\n'/\\n}"
  if [[ -z "${ALERT_WEBHOOK_URL:-}" ]]; then
    printf 'health-check: ALERT_WEBHOOK_URL is not set, nobody was told: %s\n' "$text" >&2
    return 1
  fi
  case "${ALERT_WEBHOOK_KIND:-}" in
    feishu) body="{\"msg_type\":\"text\",\"content\":{\"text\":\"$text\"}}" ;;
    dingtalk | wecom) body="{\"msgtype\":\"text\",\"text\":{\"content\":\"$text\"}}" ;;
    slack) body="{\"text\":\"$text\"}" ;;
    *) printf 'health-check: ALERT_WEBHOOK_KIND must be feishu, dingtalk, wecom or slack\n' >&2; return 1 ;;
  esac
  answer="$(post "$ALERT_WEBHOOK_URL" "$body")" || return 1
  # These answer 200 even when they refuse the message.
  case "$ALERT_WEBHOOK_KIND" in
    feishu) [[ "$answer" =~ \"(code|StatusCode)\":\ *0[,}] ]] ;;
    dingtalk | wecom) [[ "$answer" =~ \"errcode\":\ *0[,}] ]] ;;
    *) true ;;
  esac || { printf 'health-check: the message was refused\n' >&2; return 1; }
}

# languages URL: the version of the language list that a service uses.
languages() { curl --silent --fail --max-time 5 "$1" | grep -oE '"(languages_)?version": *"[0-9a-f]{12}"' | grep -oE '[0-9a-f]{12}'; }

reachable() { curl --silent --fail --max-time 5 --output /dev/null "$1"; }

# expires URL SECONDS: whether the certificate of that address ends within so
# long. An address without one, or one that does not answer, is not expiring.
expires() {
  local host="${1#https://}" certificate
  [[ "$1" == https://* ]] || return 1
  host="${host%%[/?#]*}"
  [[ "$host" == *:* ]] || host+=:443
  certificate="$(timeout 6 openssl s_client -connect "$host" -servername "${host%:*}" </dev/null 2>/dev/null)"
  [[ "$certificate" == *'BEGIN CERTIFICATE'* ]] || return 1
  ! openssl x509 -noout -checkend "$2" <<<"$certificate" >/dev/null 2>&1
}

# count UNIT PATTERN [MINUTES]: matching log lines of the last five minutes.
count() { journalctl -u "$1" --since "${3:-5} minutes ago" -o cat --no-pager 2>/dev/null | grep -cE "$2"; }

# stamp FILE: the time in it, or 0.
stamp() {
  local value=''
  [[ ! -r "$1" ]] || value="$(<"$1")"
  [[ "$value" =~ ^[0-9]+$ ]] || value=0
  printf '%s' "$value"
}

look() {
  local cloud_unit="${CLOUD_UNIT:-cloud-api.service}" agent_unit="${AGENT_UNIT:-translator-agent.service}"
  local limit="${HEALTH_ERRORS_IN_5_MINUTES:-10}" used n path offered accepted
  local failed='error_code="?(QWEN_([^R]|R[^A])|VOLCENGINE_|AST_|TRANSLATION_P)'

  reachable "${CLOUD_HEALTH_URL:-http://127.0.0.1:8080/readyz}" || problems[cloud]='账户服务（Cloud）没有响应，或者连不上数据库'
  reachable "${AGENT_HEALTH_URL:-http://127.0.0.1:18765/api/health}" || problems[agent]='翻译服务（Agent）没有响应'
  if [[ -n "${PUBLIC_HEALTH_URL:-}" ]]; then
    reachable "$PUBLIC_HEALTH_URL" || problems[public]='从公网地址访问不到服务'
    # Caddy renews a month before the end. So late, it has failed for weeks.
    ! expires "$PUBLIC_HEALTH_URL" $((14 * 86400)) || problems[certificate]='公网地址的证书不到 14 天就过期，自动续期没成功。过期后 App 会连不上'
  fi

  # Older versions do not say, and then there is nothing to compare.
  offered="$(languages "${CLOUD_LANGUAGES_URL:-http://127.0.0.1:8080/api/v1/languages}")"
  accepted="$(languages "${AGENT_HEALTH_URL:-http://127.0.0.1:18765/api/health}")"
  [[ -z "$offered" || -z "$accepted" || "$offered" == "$accepted" ]] ||
    problems[languages]='账户服务和翻译服务的语言名单不一样，有些语言会开始不了。LIVETRANS_SPEECH_LANGUAGES 两边要填得一模一样'

  n="$(count "$cloud_unit" '"status":5[0-9][0-9]')"
  ((n < limit)) || problems[cloud_errors]="账户服务 5 分钟内出错 $n 次"
  n="$(count "$agent_unit" "$failed")"
  ((n < limit)) || problems[agent_errors]="翻译 5 分钟内出错 $n 次，可能是翻译引擎有问题"
  # With few users that many never come together. Three are enough when nothing
  # worked in between, and only a translation that worked says that it is over.
  if (($(count "$agent_unit" 'event="?ast_translation_final' 15) == 0)) &&
    { [[ -e "$state/translation" ]] || (($(count "$agent_unit" "$failed" 15) >= 3)); }; then
    problems[translation]='最近的翻译全都失败了，一句都没翻出来。可能是千问欠费、密钥失效，或者连不上千问'
  fi
  n="$(count "$agent_unit" 'error_code="?SERVER_BUSY')"
  ((n == 0)) || problems[busy]="翻译人数到了上限，5 分钟内有 $n 次没接上"

  n="$(count "$agent_unit" 'error_code="?QWEN_RATE_LIMITED')"
  ((n == 0)) || problems[rate]="千问每分钟的连接次数用完了，5 分钟内有 $n 次没接上"

  for path in ${HEALTH_DISK_PATHS:-/ /opt}; do
    used="$(df -P -- "$path" 2>/dev/null | awk 'NR==2 {sub("%", "", $5); print $5}')"
    if [[ "$used" =~ ^[0-9]+$ ]] && ((used >= ${HEALTH_DISK_PERCENT:-80})); then
      problems[disk]="硬盘用了 $used%（$path）"
    fi
  done
  if [[ -r /proc/meminfo ]]; then
    used="$(awk '/^MemTotal:/ {t=$2} /^MemAvailable:/ {a=$2} END {if (t && a) printf "%d", 100 - a * 100 / t}' /proc/meminfo)"
    [[ -z "$used" ]] || ((used < ${HEALTH_MEMORY_PERCENT:-90})) || problems[memory]="内存用了 $used%"
  fi

  local backups="${BACKUP_DIR:-/opt/dngmeng/backups/daily}" good
  good="$(stamp "$backups/.last-backup-success")"
  if (($(stamp "$backups/.last-backup-failure") > good)); then
    problems[backup]='最近一次数据库备份失败了'
  elif ((now - good > 26 * 3600)); then
    problems[backup]='超过 26 小时没有新的数据库备份'
  fi
  good="$(stamp "$backups/.last-check-success")"
  if (($(stamp "$backups/.last-check-failure") > good)); then
    problems[restore]='最近一份数据库备份恢复不出来'
  elif ((now - good > 8 * 86400)); then
    problems[restore]='超过 8 天没有检查过备份能不能恢复'
  fi
}

# Each problem has a file: when it was first seen, and when somebody was told.
report() {
  local key file first told text lines=() seen=() gone=()
  for key in "${!problems[@]}"; do
    file="$state/$key"
    first=0 told=0
    [[ ! -r "$file" ]] || read -r first told _ <"$file"
    if ! [[ "$first" =~ ^[1-9][0-9]*$ && "$told" =~ ^[0-9]+$ ]]; then
      # Not worth a message yet: a restart looks like this for a moment.
      printf '%s 0 %s\n' "$now" "${problems[$key]}" >"$file"
      continue
    fi
    if ((told == 0 || now - told >= remind)); then
      lines+=("· ${problems[$key]}")
      seen+=("$key $first")
    fi
  done
  for file in "$state"/*; do
    [[ -f "$file" ]] || continue
    key="${file##*/}"
    [[ -z "${problems[$key]:-}" ]] || continue
    read -r first told text <"$file"
    if ((${told:-0} > 0)); then gone+=("$file"); lines+=("· 已恢复：$text"); else rm -f -- "$file"; fi
  done
  ((${#lines[@]} > 0)) || return 0
  # Undelivered messages are tried again next time.
  text="$(printf '%s\n' "${lines[@]}" | sort)"
  send "【$name】服务器提醒"$'\n'"$text" || return 1
  for text in "${seen[@]}"; do
    read -r key first <<<"$text"
    printf '%s %s %s\n' "$first" "$now" "${problems[$key]}" >"$state/$key"
  done
  ((${#gone[@]} == 0)) || rm -f -- "${gone[@]}"
}

if [[ "${1:-}" == --test ]]; then
  # A wrong name would only mean that no errors are ever found.
  if command -v systemctl >/dev/null; then
    for unit in "${CLOUD_UNIT:-cloud-api.service}" "${AGENT_UNIT:-translator-agent.service}"; do
      systemctl cat "$unit" >/dev/null 2>&1 || { printf 'health-check: there is no service %s\n' "$unit" >&2; exit 1; }
    done
  fi
  send "【$name】这是一条测试消息，报警已经接通" && printf 'health-check: sent\n'
  exit
fi
mkdir -p -- "$state" || exit 1
look
report
status=$?
# An outside service can notice when this stops coming: a dead server cannot
# tell anybody itself.
if [[ -n "${HEARTBEAT_URL:-}" ]]; then post "$HEARTBEAT_URL" >/dev/null || status=1; fi
exit "$status"
