#!/usr/bin/env bash
# 用已经选好的模拟器跑界面测试。测试把 before-drag / after-drag 等截图写进 screenshots/。
set -euo pipefail

UDID=$(cat .sim-udid)
xcrun simctl boot "$UDID" || true
xcrun simctl bootstatus "$UDID" -b

# 界面测试在沙箱里，截不到完整画面。测试丢一个请求文件，这里在沙箱外截 1179×2556。
mkdir -p screenshots/.requests
rm -f screenshots/.requests/stop
(
  while [ ! -f screenshots/.requests/stop ]; do
    for req in screenshots/.requests/*.req; do
      [ -e "$req" ] || continue
      name=$(basename "$req" .req)
      if xcrun simctl io "$UDID" screenshot --type=png --mask=ignored "screenshots/$name"; then
        rm -f "$req"
        touch "screenshots/.requests/${name}.done"
      fi
    done
    sleep 0.15
  done
) &
watcher=$!

set +e
xcodebuild test \
  -project LiveTrans.xcodeproj \
  -scheme LiveTrans \
  -configuration Debug \
  -destination "id=$UDID" \
  -derivedDataPath build \
  -only-testing:LiveTransUITests \
  CODE_SIGNING_ALLOWED=NO
status=$?
touch screenshots/.requests/stop
wait "$watcher" || true
rm -rf screenshots/.requests
exit "$status"
