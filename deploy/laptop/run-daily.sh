#!/bin/zsh
# Seller Care Center daily collector (runs on the analyst's laptop at 10:00 through launchd).
# Runs "htcrm collect": every external scenario's queries go through the local DK data connector
# (pinned query list) and the results are sent to the server's intake API.
#
# Retry rule: only a failure that is known not to have executed a query (database or server not
# reachable, exit code 3) is retried, every 15 minutes until 12:45 Tehran time. A query that failed
# halfway (outcome unknown, exit code 1) is never retried automatically; the panel shows a warning.
#
# Settings: ~/.config/seller-care/collector.env (mode 600, no secrets) with
#   HTCRM_BIN, HT_INTAKE_URL, HT_CONNECTOR_ROLES, HT_CONNECTOR_PYTHON, HT_CONNECTOR_SCRIPT, HT_COLLECT_DIR
# API key: macOS Keychain item "seller-care-intake" (account = $USER), never in a file or the repo:
#   security add-generic-password -s seller-care-intake -a "$USER" -w
set -u
CONF="${SELLER_CARE_CONF:-$HOME/.config/seller-care/collector.env}"
LOG_DIR="$HOME/Library/Logs/seller-care"
mkdir -p "$LOG_DIR" && chmod 700 "$LOG_DIR"
LOG="$LOG_DIR/collect-$(TZ=Asia/Tehran date +%Y-%m-%d).log"
say() { print -r -- "$(TZ=Asia/Tehran date '+%Y-%m-%d %H:%M:%S') $*" >> "$LOG"; }
notify() { /usr/bin/osascript -e "display notification \"$1\" with title \"Seller Care Center\"" >/dev/null 2>&1 || true; }

if [[ ! -f "$CONF" || "$(stat -f %Lp "$CONF")" != "600" ]]; then
  say "settings file missing or not mode 600: $CONF"; notify "تنظیمات اجراکنندهٔ روزانه پیدا نشد"; exit 1
fi
set -a; source "$CONF"; set +a
HT_INTAKE_TOKEN="$(/usr/bin/security find-generic-password -s seller-care-intake -a "$USER" -w 2>/dev/null)" || {
  say "API key not found in Keychain (seller-care-intake)"; notify "کلید API در Keychain نیست"; exit 1; }
export HT_INTAKE_TOKEN

while true; do
  say "collect start"
  "$HTCRM_BIN" collect >> "$LOG" 2>&1
  rc=$?
  say "collect exit $rc"
  case $rc in
    0) exit 0 ;;
    3) if (( $(TZ=Asia/Tehran date +%H%M) >= 1245 )); then
         say "still not reachable at 12:45; giving up for today"; notify "ورودی امروز فرستاده نشد: دیتابیس یا سرور در دسترس نبود"; exit 3
       fi
       sleep 900 ;;
    *) notify "ورودی امروز خطا داشت؛ لاگ: $LOG"; exit 1 ;;
  esac
done
