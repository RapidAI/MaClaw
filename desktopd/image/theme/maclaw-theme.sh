#!/bin/sh
# Started by XFCE autostart: wallpaper, compositor, dock (in that order).
xsetroot -solid '#d7dee8'
# Theme variant (wallpaper, GTK/xfwm4/icon theme, Plank theme, top bar).
/usr/bin/maclaw-theme-variant
pgrep -u "$(id -u)" -x picom >/dev/null || picom --config /etc/xdg/picom.conf --daemon
sleep 1
# A centered dock does not shrink the full-width work area. Reserve the dock
# height so a maximized window stops above it. Same value as DOCK_RESERVE_PX.
# maclaw-theme-variant resets the xfwm4 theme above, so this stays after it.
xfconf-query -c xfwm4 -p /general/margin_bottom -n -t int -s 56
# Bot displays run their own Plank (per-bot dock); only a dock on this
# DISPLAY counts.
for p in $(pgrep -u "$(id -u)" -x plank); do
  tr '\0' '\n' </proc/$p/environ 2>/dev/null | grep -qx "DISPLAY=$DISPLAY" && exit 0
done
exec plank
