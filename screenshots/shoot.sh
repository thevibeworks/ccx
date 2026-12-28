#!/bin/sh
# Retake the README's pictures: screenshots/shoot.sh (needs Go, Python and Playwright for Node).
# The sessions are invented (demo.py) and nothing of yours is read: HOME and the XDG
# directories point into a temporary one.
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'kill "$pid" 2>/dev/null || true; rm -rf "$tmp"' EXIT
(cd "$here/.." && go build -o "$tmp/ccx" ./cmd/ccx)
python3 "$here/demo.py" "$tmp/home/.claude" "$tmp/data"
# Afternoon somewhere, so that "Today" has a day behind it.
TZ="Etc/GMT$(date -u +%H | awk '{ d = $1 - 16; if (d < -14) d += 24; printf "%+d", d }')"
export TZ
HOME="$tmp/home" XDG_CONFIG_HOME="$tmp/config" XDG_DATA_HOME="$tmp/data" XDG_CACHE_HOME="$tmp/cache" "$tmp/ccx" web -p 8399 --no-open >"$tmp/log" 2>&1 &
pid=$!
sleep 2
NODE_PATH="${NODE_PATH:-$(npm root -g)}" node "$here/shoot.cjs" http://localhost:8399 "$here"
