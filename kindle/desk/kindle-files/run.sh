#!/bin/sh
# Desk Buddy: hand the screen to the desk app, then give it back to the Kindle.
# Started by "Desk Buddy.sh" in the documents folder. Log: /mnt/us/desk/desk.log
# "run.sh --koreader": started by the KOReader plugin (deskbuddy.koplugin), which waits
# for this script and redraws itself afterwards. Then the Kindle UI is put back exactly
# as KOReader had it (paused or not) instead of being woken up and sent Home.
DIR=/mnt/us/desk
LOG=$DIR/desk.log
UI_PROCS="cvm kppMainApp mesquite webreader"
MODE=kindle
[ "$1" = "--koreader" ] && MODE=koreader

# Needs root (touchscreen, Kindle UI). The library starts scripts as a normal user.
if [ "$(id -u)" -ne 0 ]; then
  exec /var/local/mkk/su -c "/bin/sh $DIR/run.sh $1"
fi

# Only one copy at a time.
if [ -f /tmp/desk.pid ] && kill -0 "$(cat /tmp/desk.pid)" 2>/dev/null; then exit 0; fi
echo $$ > /tmp/desk.pid

# KOReader mode: remember which Kindle UI processes were running and which were paused.
UI_RUNNING=""
UI_PAUSED=""
SCREENSAVER_WAS=0
if [ "$MODE" = koreader ]; then
  for p in $UI_PROCS; do
    for pid in $(pidof "$p" 2>/dev/null); do
      if [ "$(awk '{print $3}' "/proc/$pid/stat" 2>/dev/null)" = "T" ]; then
        UI_PAUSED="$UI_PAUSED $pid"
      else
        UI_RUNNING="$UI_RUNNING $pid"
      fi
    done
  done
  SCREENSAVER_WAS=$(lipc-get-prop com.lab126.powerd preventScreenSaver 2>/dev/null || echo 0)
fi

restore_koreader() {
  for pid in $UI_RUNNING; do kill -CONT "$pid" 2>/dev/null; done
  for pid in $UI_PAUSED; do kill -STOP "$pid" 2>/dev/null; done
  lipc-set-prop com.lab126.powerd preventScreenSaver "${SCREENSAVER_WAS:-0}" 2>/dev/null
  rm -f /tmp/desk.pid
  echo "== back to KOReader $(date)" >> "$LOG"
}

restore() {
  if [ "$MODE" = koreader ]; then restore_koreader; return; fi
  killall -CONT cvm kppMainApp mesquite webreader 2>/dev/null            # wake the Kindle UI
  lipc-set-prop com.lab126.pillow disableEnablePillow enable 2>/dev/null # top bar back
  lipc-set-prop com.lab126.powerd preventScreenSaver 0 2>/dev/null
  # Make the Kindle redraw its own screen: open Settings, then go Home.
  lipc-set-prop com.lab126.appmgrd start app://com.lab126.booklet.settings 2>/dev/null
  sleep 2
  lipc-set-prop com.lab126.appmgrd start app://com.lab126.booklet.home 2>/dev/null
  rm -f /tmp/desk.pid
  echo "== restored $(date)" >> "$LOG"
}
trap restore EXIT
trap 'exit 1' INT TERM HUP

{
  echo "== start ($MODE) $(date)"
  # Keep the log small.
  [ "$(wc -c < "$LOG" 2>/dev/null || echo 0)" -gt 200000 ] && tail -c 50000 "$LOG" > "$LOG.old" && mv "$LOG.old" "$LOG"
} >> "$LOG" 2>&1

if [ "$MODE" = koreader ]; then
  export DESK_HOST=koreader                               # the app leaves the Kindle UI to us
  lipc-set-prop com.lab126.powerd preventScreenSaver 1      # no screensaver or sleep
  killall -STOP $UI_PROCS 2>/dev/null                       # KOReader keeps the top bar hidden already
else
  # Let the launcher's own pop-up finish before freezing the Kindle UI.
  sleep 3
  lipc-set-prop com.lab126.powerd preventScreenSaver 1      # no screensaver or sleep
  lipc-set-prop com.lab126.pillow disableEnablePillow disable # hide the top bar
  killall -STOP $UI_PROCS 2>/dev/null                       # pause the Kindle UI so it can't draw over us
fi

# Run from /tmp so it works whether or not /mnt/us allows running programs.
# Exit code 3: the app has installed an update over Wi-Fi (into $DIR/desk, old one kept
# as desk.old): start again with the new one. (Older builds left it in desk.new.)
while :; do
  cp "$DIR/desk" /tmp/desk-bin && chmod +x /tmp/desk-bin
  /tmp/desk-bin -config "$DIR/config.json" >> "$LOG" 2>&1
  code=$?
  echo "== app exited ($code) $(date)" >> "$LOG"
  if [ "$code" -eq 3 ]; then
    if [ -s "$DIR/desk.new" ]; then
      mv -f "$DIR/desk" "$DIR/desk.old"
      mv -f "$DIR/desk.new" "$DIR/desk"
    fi
    sync
    echo "== updated, starting the new version" >> "$LOG"
    continue
  fi
  break
done
