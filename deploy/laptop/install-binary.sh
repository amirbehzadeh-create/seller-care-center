#!/bin/zsh
# Installs the laptop collector binary to a fixed place, apart from the repo's bin/htcrm, so
# rebuilding during development never changes the program the 10:00 job runs (macOS asks again
# for Desktop access whenever that program file changes). Then runs the preflight job, so any
# permission prompt appears now, while you are at the laptop.
#   zsh deploy/laptop/install-binary.sh            (from the repo, after go build -o bin/htcrm ./cmd/htcrm)
set -eu
REPO="${0:A:h:h:h}"
DEST_DIR="$HOME/Library/Application Support/seller-care"
mkdir -p "$DEST_DIR" && chmod 700 "$DEST_DIR"
[[ -x "$REPO/bin/htcrm" ]] || { print -u2 "build first: go build -o bin/htcrm ./cmd/htcrm"; exit 1; }
cp "$REPO/bin/htcrm" "$DEST_DIR/htcrm.new"
chmod 755 "$DEST_DIR/htcrm.new"
mv -f "$DEST_DIR/htcrm.new" "$DEST_DIR/htcrm"
print "installed: $DEST_DIR/htcrm ($(cd "$REPO" && git rev-parse --short HEAD 2>/dev/null || print unknown))"
if launchctl print "gui/$(id -u)/com.sellercare.preflight" >/dev/null 2>&1; then
  print "running the preflight job; if macOS shows a permission window, click Allow"
  launchctl kickstart "gui/$(id -u)/com.sellercare.preflight"
  for i in {1..90}; do
    sleep 2
    launchctl print "gui/$(id -u)/com.sellercare.preflight" | grep -q 'state = running' || break
  done
  grep -E 'preflight' "$HOME/Library/Logs/seller-care/collect-$(TZ=Asia/Tehran date +%Y-%m-%d).log" | tail -3
else
  print "preflight job not installed (com.sellercare.preflight); see deploy/laptop/com.sellercare.preflight.plist"
fi
