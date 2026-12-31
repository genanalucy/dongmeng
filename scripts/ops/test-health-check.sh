#!/usr/bin/env bash
# Tests health-check.sh with stand-ins for the network and the journal.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
bad() { echo "FAIL: $*" >&2; [[ ! -s "$work/sent" ]] || cat "$work/sent" >&2; exit 1; }
printf '#!/usr/bin/env bash\nexit 0\n' >"$work/systemctl"
mkdir "$work/bin" "$work/backups"
cat >"$work/bin/curl" <<'S'
#!/usr/bin/env bash
data=''; url=''
while (($#)); do
  case "$1" in --data-binary) data="$2"; shift ;; http*) url="$1" ;; esac
  shift
done
if [[ -n "$url" ]]; then
  ! grep -qF -f "$WORK/down" <<<"$url" 2>/dev/null || exit
  case "$url" in *languages) cat "$WORK/offered" ;; */api/health) cat "$WORK/accepted" ;; esac 2>/dev/null
  exit 0
fi
url="$(cat)"
if [[ "$url" == *heartbeat* ]]; then echo beat >>"$WORK/beats"; exit 0; fi
[[ ! -e "$WORK/webhook-down" ]] || exit 22
printf '%s\n' "$data" >>"$WORK/sent"
cat "$WORK/answer"
S
cat >"$work/bin/journalctl" <<'S'
#!/usr/bin/env bash
cat "$WORK/log-$2" 2>/dev/null
S
cat >"$work/bin/df" <<'S'
#!/usr/bin/env bash
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\nx 1 1 1 %s%% /\n' "$(cat "$WORK/disk")"
S
# Certificates: "s_client" hands one out, "x509 -checkend N" fails when it ends within N seconds.
cat >"$work/bin/openssl" <<'S'
#!/usr/bin/env bash
if [[ "$1" == s_client ]]; then
  printf '%s\n' "$*" >>"$WORK/tls"
  [[ ! -e "$WORK/cert" ]] || echo '-----BEGIN CERTIFICATE-----'
  exit 0
fi
grep -q 'BEGIN CERTIFICATE' || exit 1
while (($#)); do
  if [[ "$1" == -checkend ]]; then (($(cat "$WORK/cert") > $2)); exit; fi
  shift
done
S
mv "$work/systemctl" "$work/bin/"
chmod +x "$work/bin"/*
export WORK="$work" PATH="$work/bin:$PATH" HEALTH_STATE_DIR="$work/state" BACKUP_DIR="$work/backups" HEALTH_MEMORY_PERCENT=101
export ALERT_WEBHOOK_KIND=feishu ALERT_WEBHOOK_URL=https://hook.example/secret HEARTBEAT_URL=https://heartbeat.example/x
echo '{"code":0,"msg":"success"}' >"$work/answer"
echo 40 >"$work/disk"
fresh() { date -u +%s | tee "$work/backups/.last-backup-success" >"$work/backups/.last-check-success"; }
fresh
run() { bash "$here/health-check.sh" "$@" >"$work/out" 2>&1; }
sent() { [[ -e "$work/sent" ]] && wc -l <"$work/sent" | tr -d ' ' || echo 0; }
expect() { [[ "$(sent)" == "$1" ]] || bad "$2: $(sent) messages, expected $1"; }
last() { tail -n 1 "$work/sent"; }

run; run; expect 0 'all is well'
[[ "$(wc -l <"$work/beats")" -eq 2 ]] || bad 'heartbeat'
echo :8080 >"$work/down"; run; expect 0 'a restart is not worth a message'
rm "$work/down"; run; run; expect 0 'over before anybody was told'
echo :8080 >"$work/down"; run; run; expect 1 'the service is down'
[[ "$(last)" == *账户服务* && "$(last)" != *secret* ]] || bad 'text'
run; run; expect 1 'told only once'
# Six hours later.
old=$(($(date -u +%s) - 6 * 3600 - 60)); echo "$old $old x" >"$work/state/cloud"
run; expect 2 'a reminder'
rm "$work/down"; run; expect 3 'over'; [[ "$(last)" == *已恢复* ]] || bad 'recovery text'
run; expect 3 'over is said once'

for _ in {1..12}; do echo '{"msg":"http request","status":500}'; done >"$work/log-cloud-api.service"
for _ in {1..6}; do echo 'event=ast_error error_code=QWEN_UPSTREAM_ERROR'; echo 'event=ast_error error_code=QWEN_RESPONSE_FAILED'; done >"$work/log-translator-agent.service"
echo 'event=server_full error_code=SERVER_BUSY' >>"$work/log-translator-agent.service"
echo 'event=ast_start_failed error_code=QWEN_RATE_LIMITED' >>"$work/log-translator-agent.service"
echo 93 >"$work/disk"
echo $(($(date -u +%s) + 5)) >"$work/backups/.last-backup-failure"
echo $(($(date -u +%s) - 9 * 86400)) >"$work/backups/.last-check-success"
run; run; expect 4 'several problems are one message'
for want in 出错\ 12\ 次 翻译\ 5\ 分钟内出错\ 12 每分钟 上限 93% 备份失败 超过\ 8\ 天; do [[ "$(last)" == *"$want"* ]] || bad "missing: $want"; done

# Nothing is forgotten while the message cannot be delivered.
rm "$work"/log-* "$work/backups/.last-backup-failure"; echo 40 >"$work/disk"; fresh
touch "$work/webhook-down"; run && bad 'an undelivered message must fail'
rm "$work/webhook-down"; echo '{"code":19024,"msg":"no"}' >"$work/answer"; run && bad 'a refused message must fail'
echo '{"code":0}' >"$work/answer"; before="$(sent)"; run; expect $((before + 1)) 'sent again'; [[ "$(last)" == *已恢复* ]] || bad 'recovery after a failure'

# The two services must offer the same languages. An old version says nothing.
before="$(sent)"
echo '{"version":"0123456789ab","languages":[{"code":"zh"}]}' >"$work/offered"
echo '{"status":"ok","service":"translator-agent"}' >"$work/accepted"
run; run; expect "$before" 'an older translation service'
echo '{"status":"ok","service":"translator-agent","languages_version":"0123456789ab"}' >"$work/accepted"
run; run; expect "$before" 'the same languages'
echo '{"status":"ok","service":"translator-agent","languages_version":"ba9876543210"}' >"$work/accepted"
run; run; expect $((before + 1)) 'different languages'; [[ "$(last)" == *语言名单* ]] || bad 'languages text'
rm "$work/offered" "$work/accepted"; run; expect $((before + 2)) 'the languages are the same again'

# With few users ten errors never come together. When nothing works at all,
# three are enough, and only a translation that worked ends it.
agent_log="$work/log-translator-agent.service"
echo 'event=ast_translation_final error_code=""' >"$agent_log"; run
before="$(sent)"
for _ in 1 2; do echo 'event=ast_start_failed error_code=QWEN_CONNECT_FAILED'; done >"$agent_log"
run; run; expect "$before" 'two errors'
echo 'event=ast_start_failed error_code=QWEN_CONNECT_FAILED' >>"$agent_log"
run; run; expect $((before + 1)) 'nothing works'; [[ "$(last)" == *全都失败* ]] || bad 'nothing works text'
rm "$agent_log"; run; run; expect $((before + 1)) 'nobody tried again, so nobody knows'
echo 'event=ast_translation_final error_code=""' >"$agent_log"; run
expect $((before + 2)) 'it works again'; [[ "$(last)" == *已恢复*全都失败* ]] || bad 'works again text'
for _ in {1..5}; do echo 'event=ast_error error_code=QWEN_UPSTREAM_ERROR'; done >>"$agent_log"
run; run; expect $((before + 2)) 'some errors among translations that work'
for _ in {1..5}; do echo 'event=ast_start_failed error_code=QWEN_RATE_LIMITED'; done >"$agent_log"
run; run; expect $((before + 3)) 'too many connections is a problem of its own'; [[ "$(last)" != *全都失败* ]] || bad 'rate limit text'
rm "$agent_log"; run

# Certificates renew by themselves a month before they end. Say so while there is time.
before="$(sent)"
echo $((40 * 86400)) >"$work/cert"; run; run; expect "$before" 'no public address, no certificate to look at'
[[ ! -e "$work/tls" ]] || bad 'asked for a certificate without a public address'
export PUBLIC_HEALTH_URL=https://api.example:8443/readyz
run; run; expect "$before" 'a certificate that lasts'
[[ "$(tail -n 1 "$work/tls")" == *'-connect api.example:8443'*'-servername api.example'* ]] || bad "certificate of: $(tail -n 1 "$work/tls")"
echo $((13 * 86400)) >"$work/cert"; run; run; expect $((before + 1)) 'a certificate that ends soon'
[[ "$(last)" == *证书*14\ 天* ]] || bad 'certificate text'
echo $((89 * 86400)) >"$work/cert"; run; expect $((before + 2)) 'the certificate was renewed'; [[ "$(last)" == *已恢复* ]] || bad 'renewed text'
rm "$work/cert"; run; run; expect $((before + 2)) 'no answer is what the check of the public address is for'
echo 5 >"$work/cert"; PUBLIC_HEALTH_URL=http://api.example/readyz run; PUBLIC_HEALTH_URL=http://api.example/readyz run
expect $((before + 2)) 'an address without a certificate'
unset PUBLIC_HEALTH_URL; rm "$work/cert"

for kind in dingtalk wecom; do
  echo '{"errcode":0,"errmsg":"ok"}' >"$work/answer"; ALERT_WEBHOOK_KIND=$kind run --test || bad "$kind"
  echo '{"errcode":310000}' >"$work/answer"; ALERT_WEBHOOK_KIND=$kind run --test && bad "$kind refused"
done
ALERT_WEBHOOK_KIND=other run --test && bad 'unknown kind'
if command -v node >/dev/null; then
  HEALTH_SERVER_NAME='a"b\c' run --test || true
  tail -n 1 "$work/sent" | node -e 'JSON.parse(require("fs").readFileSync(0,"utf8"))' || bad 'not JSON'
fi
echo 'health-check: all tests passed'
