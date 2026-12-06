#!/bin/zsh
# Seller Care Center daily collector (runs on the analyst's laptop at 10:00 through launchd).
# Runs "htcrm collect": every external scenario's queries go through the local DK data connector
# (pinned query list) and the results are sent to the server's intake API.
#
# Retry rule: only a failure that is known not to have executed a query (database or server not
# reachable, exit code 3) is retried, every 15 minutes until 12:45 Tehran time. A query that failed
# halfway (outcome unknown, exit code 1) is never retried automatically; the panel shows a warning.
#
# A failed scenario is not retried automatically. After checking the error in the log, resend just
# that one by hand (it queries again and replaces today's input on the server):
#   zsh run-daily.sh --retry CALL-03
#
# macOS asks once per program (htcrm, the connector's python) for access to the Desktop folder,
# and again after the program file changes. Every run starts with a preflight in which htcrm and the
# connector's python each touch the vault once (no server call, no query), with a 2-minute limit: a
# permission prompt nobody answers is then reported instead of hanging the job. After updating the
# binary (install-binary.sh) or python, run the preflight job while at the laptop:
#   launchctl kickstart gui/$(id -u)/com.sellercare.preflight
#
# Snapshot day folders (seller names and numbers) older than HT_COLLECT_KEEP_DAYS (default 14) are
# deleted by the collector; logs older than 30 days are deleted here.
#
# Settings: ~/.config/seller-care/collector.env (mode 600, no secrets) with
#   HTCRM_BIN, HT_INTAKE_URL, HT_CONNECTOR_ROLES, HT_CONNECTOR_PYTHON, HT_CONNECTOR_SCRIPT, HT_COLLECT_DIR
# API key: macOS Keychain item "seller-care-intake" (account = $USER), never in a file or the repo:
#   security add-generic-password -s seller-care-intake -a "$USER" -w
set -u
RETRY="" PREFLIGHT=""
if [[ "${1:-}" == "--preflight" ]]; then
  PREFLIGHT=1
elif [[ "${1:-}" == "--retry" ]]; then
  RETRY="${2:-}"
  if [[ ! "$RETRY" =~ '^[A-Z]+-[0-9]+$' ]]; then
    print -u2 "usage: zsh $0 --retry CALL-03"; exit 2
  fi
fi
CONF="${SELLER_CARE_CONF:-$HOME/.config/seller-care/collector.env}"
LOG_DIR="$HOME/Library/Logs/seller-care"
mkdir -p "$LOG_DIR" && chmod 700 "$LOG_DIR"
find "$LOG_DIR" -name 'collect-*.log' -type f -mtime +30 -delete 2>/dev/null
LOG="$LOG_DIR/collect-$(TZ=Asia/Tehran date +%Y-%m-%d).log"
say() { print -r -- "$(TZ=Asia/Tehran date '+%Y-%m-%d %H:%M:%S') $*" >> "$LOG"; [[ -n "$RETRY$PREFLIGHT" ]] && print -r -- "$*"; return 0; }
notify() { /usr/bin/osascript -e "display notification \"$1\" with title \"Seller Care Center\"" >/dev/null 2>&1 || true; }

# Scenario lines from the collector: msg=scenario code=CALL-03 status=failed name="..." ...
# (slog writes the zero-width non-joiner of Persian names as the 6-character escape backslash-u200c).
ZWNJ=$'\xe2\x80\x8c'  # zero-width non-joiner, as bytes (launchd may run without a UTF-8 locale)
scenario_lines() { print -r -- "$OUT" | grep 'msg=scenario code=' | grep -- "status=$1 "; }
label_of() { local n; n="$(print -r -- "$1" | sed -n 's/.*name="\([^"]*\)".*/\1/p')"; n="${n//\\u200c/$ZWNJ}"; print -r -- "«$n» ($(print -r -- "$1" | sed -n 's/.*code=\([^ ]*\) .*/\1/p'))"; }

# run_watched <seconds> <command...>: runs the command with a time limit. Output goes to $OUT (and
# the log), the exit code to $rc; 124 when the limit was reached and the command was stopped.
OUT="" rc=0
run_watched() {
  local limit=$1 tmp pid waited=0
  shift
  tmp="$(/usr/bin/mktemp -t seller-care)" || { OUT="mktemp failed"; rc=1; return; }
  "$@" > "$tmp" 2>&1 &
  pid=$!
  while kill -0 $pid 2>/dev/null; do
    if (( waited >= limit )); then
      kill -9 $pid 2>/dev/null
      break
    fi
    sleep 2
    (( waited += 2 ))
  done
  wait $pid 2>/dev/null
  rc=$?
  (( waited >= limit )) && rc=124
  OUT="$(<"$tmp")"
  /bin/rm -f -- "$tmp"
  [[ -n "$OUT" ]] && print -r -- "$OUT" >> "$LOG"
  [[ -n "$RETRY$PREFLIGHT" && -n "$OUT" ]] && print -r -- "$OUT"
  return 0
}
run_collect() { run_watched 3600 "$HTCRM_BIN" collect "$@"; }

# preflight: htcrm and the connector's python each touch the vault once (2-minute limit each).
PREFLIGHT_LIMIT="${SELLER_CARE_PREFLIGHT_LIMIT:-120}"
preflight() {
  local who
  for who in htcrm python; do
    if [[ $who == htcrm ]]; then
      run_watched "$PREFLIGHT_LIMIT" "$HTCRM_BIN" collect -preflight
    else
      run_watched "$PREFLIGHT_LIMIT" "$HT_CONNECTOR_PYTHON" "$HT_CONNECTOR_SCRIPT" check
    fi
    if (( rc == 124 )); then
      say "preflight: $who waited over $PREFLIGHT_LIMIT seconds, most likely for a macOS permission (Desktop folder); stopped"
      notify "macOS برای $who اجازهٔ دسترسی به Desktop می‌خواهد. پنجره را Allow کنید و دوباره اجرا کنید: launchctl kickstart gui/$(id -u)/com.sellercare.preflight"
      return 1
    elif (( rc != 0 )); then
      say "preflight: $who failed (exit $rc)"
      notify "بررسی پیش از اجرا برای $who خطا داشت؛ لاگ: $LOG"
      return 1
    fi
  done
  say "preflight ok"
}

if [[ ! -f "$CONF" || "$(stat -f %Lp "$CONF")" != "600" ]]; then
  say "settings file missing or not mode 600: $CONF"; notify "تنظیمات اجراکنندهٔ روزانه پیدا نشد"; exit 1
fi
set -a; source "$CONF"; set +a
HT_INTAKE_TOKEN="$(/usr/bin/security find-generic-password -s seller-care-intake -a "$USER" -w 2>/dev/null)" || {
  say "API key not found in Keychain (seller-care-intake)"; notify "کلید API در Keychain نیست"; exit 1; }
export HT_INTAKE_TOKEN

if [[ -n "$PREFLIGHT" ]]; then
  say "preflight start"
  preflight && notify "بررسی پیش از اجرا درست بود: htcrm و کانکتور به پوشهٔ vault دسترسی دارند"
  exit $?
fi
preflight || exit 1

if [[ -n "$RETRY" ]]; then
  say "manual retry $RETRY start"
  run_collect -scenario "$RETRY" -force
  say "manual retry $RETRY exit $rc"
  line="$(print -r -- "$OUT" | grep "msg=scenario code=$RETRY " | tail -1)"
  case $rc in
    0) if [[ -z "$line" ]]; then
         say "the server did not ask for $RETRY today (not active, not on daily intake, or not its day)"
       else
         notify "ورودی $(label_of "$line") دوباره فرستاده شد"
       fi ;;
    3) notify "ارسال دوبارهٔ $RETRY انجام نشد: دیتابیس یا سرور در دسترس نبود" ;;
    124) notify "ارسال دوبارهٔ $RETRY بعد از یک ساعت تمام نشد و متوقف شد؛ لاگ: $LOG" ;;
    *) notify "ارسال دوبارهٔ $RETRY باز هم خطا داشت؛ لاگ: $LOG" ;;
  esac
  exit $rc
fi

while true; do
  say "collect start"
  run_collect
  say "collect exit $rc"
  case $rc in
    0) exit 0 ;;
    124) say "collect did not finish within an hour; stopped"; notify "ورودی امروز بعد از یک ساعت تمام نشد و متوقف شد؛ لاگ: $LOG"; exit 1 ;;
    3) if (( $(TZ=Asia/Tehran date +%H%M) >= 1245 )); then
         say "still not reachable at 12:45; giving up for today"; notify "ورودی امروز فرستاده نشد: دیتابیس یا سرور در دسترس نبود"; exit 3
       fi
       sleep 900 ;;
    *) labels=() codes=()
       while IFS= read -r line; do
         [[ -z "$line" ]] && continue
         labels+=("$(label_of "$line")")
         codes+=("$(print -r -- "$line" | sed -n 's/.*code=\([^ ]*\) .*/\1/p')")
       done <<< "$(scenario_lines failed)"
       if (( ${#codes} )); then
         for c in "${(@u)codes}"; do say "to resend after checking the error: zsh $0 --retry $c"; done
         notify "ورودی ${(j:، :)${(@u)labels}} خطا داشت. بعد از دیدن لاگ: run-daily.sh --retry ${codes[1]}"
       else
         notify "ورودی امروز خطا داشت؛ لاگ: $LOG"
       fi
       exit 1 ;;
  esac
done
