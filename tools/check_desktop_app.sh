#!/usr/bin/env bash
# Starts an installed MimoX on a Linux or macOS desktop and checks what only
# the real app shows: its window comes up with mimoxd behind it, mimox-svc is
# seen, a second start hands its link over and ends. CI runs it.
#
#   bash tools/check_desktop_app.sh <mimox executable> <screenshot.png>
set -euo pipefail
app=$1 shot=$2
export MIMOX_V3_DATA_DIR=$(mktemp -d)/v3
ctl() { "$(dirname "$app")/mimoxctl" --data-dir "$MIMOX_V3_DATA_DIR" "$@"; }
log=$(mktemp)
"$app" >"$log" 2>&1 &
pid=$!
finish() {
  code=$?
  [ "$code" = 0 ] || cat "$log"
  kill "$pid" 2>/dev/null || true
  pkill -x mimoxd || true
}
trap finish EXIT

for _ in $(seq 60); do
  if status=$(ctl session inspect 2>/dev/null); then break; fi
  kill -0 "$pid"
  sleep 1
done
echo "$status"
grep -q 'tun true' <<<"$status"
sleep 15 # let the home page draw, in software on CI
if [ "$(uname)" = Darwin ]; then
  screencapture -x "$shot"
else
  # CI explicitly requests Mesa software GL. Check the installed runner,
  # not just that a daemon started while the window was loading.
  if [[ ${GALLIUM_DRIVER:-} == llvmpipe && ${G_MESSAGES_DEBUG:-} == all &&
        -z ${MIMOX_LINUX_RENDERER:-} && -z ${FLUTTER_LINUX_RENDERER:-} ]]; then
    grep -Fq 'llvmpipe detected, using Skia OpenGL' "$log"
  fi
  import -window root "$shot"
  # A second start with a link: macOS never starts one.
  timeout 20 "$app" 'mimox://import?url=https%3A%2F%2Fexample.com%2Fsub&name=Link'
  sleep 3
  import -window root "${shot%.png}-link.png"
  test "$(pgrep -xc mimox)" = 1
  grep -q "$(dirname "$app")/mimox" ~/.local/share/applications/io.github.seweratian.mimox.desktop /usr/share/applications/io.github.seweratian.mimox.desktop 2>/dev/null
  test "$(xdg-mime query default x-scheme-handler/mimox)" = io.github.seweratian.mimox.desktop
fi
kill -0 "$pid"
echo 'app ok'
