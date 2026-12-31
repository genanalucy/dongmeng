#!/usr/bin/env bash
# Tests set-alert-webhook.sh with a stand-in for the network.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
bad() { echo "FAIL: $*" >&2; cat "$work/out" >&2; exit 1; }
mkdir "$work/bin"
printf '#!/usr/bin/env bash\nexit 0\n' >"$work/bin/systemctl"
printf '#!/usr/bin/env bash\ncat >"$WORK/asked"\ncat "$WORK/answer"\n' >"$work/bin/curl"
chmod +x "$work/bin"/*
export WORK="$work" PATH="$work/bin:$PATH" OPS_ENV_FILE="$work/ops.env"
printf 'PGHOST=/run/x\nALERT_WEBHOOK_KIND=\nALERT_WEBHOOK_URL=\nBACKUP_DIR=/b\n' >"$work/ops.env"
cp "$work/ops.env" "$work/before"
run() { printf '%s\n' "$1" | bash "$here/set-alert-webhook.sh" >"$work/out" 2>&1; }
same() { cmp -s "$work/ops.env" "$work/before" || bad "$1 changed the settings"; }

echo '{"errcode":310000,"errmsg":"keywords not in content"}' >"$work/answer"
! run 'https://oapi.dingtalk.com/robot/send?access_token=s3cret' || bad 'a refusal passed'
same 'a refused message'
for url in '' 'hello' 'http://open.feishu.cn/x' 'https://example.com/x' 'https://open.feishu.cn/x"$(id)'; do
  ! run "$url" || bad "accepted: $url"
  same "$url"
done
echo '{"errcode":0,"errmsg":"ok"}' >"$work/answer"
run ' https://oapi.dingtalk.com/robot/send?access_token=s3cret ' || bad 'a good address'
! grep -q s3cret "$work/out" || bad 'the address was printed'
grep -q 's3cret' "$work/asked" || bad 'asked somewhere else'
echo '{"code":0}' >"$work/answer"
run 'https://open.feishu.cn/open-apis/bot/v2/hook/ab-12' || bad 'another address'
printf 'PGHOST=/run/x\nBACKUP_DIR=/b\nALERT_WEBHOOK_KIND=feishu\nALERT_WEBHOOK_URL="https://open.feishu.cn/open-apis/bot/v2/hook/ab-12"\n' | cmp -s - "$work/ops.env" || { cat "$work/ops.env"; bad 'settings'; }
[[ "$(ls "$work" | grep -c 'ops.env')" -eq 1 ]] || bad 'something was left behind'
echo 'set-alert-webhook: all tests passed'
