#!/bin/sh
# maclaw-theme-variant <clean|dark|colorful|topbar|soft25|soft40|soft55|soft-topbar>
# Applies a desktop look to the running XFCE session (live) and remembers it
# in ~/.config/maclaw-theme. Without an argument: the remembered variant,
# else /etc/maclaw/theme, else "clean".
v="$1"
[ -n "$v" ] || v=$(cat "$HOME/.config/maclaw-theme" 2>/dev/null)
[ -n "$v" ] || v=$(cat /etc/maclaw/theme 2>/dev/null)
[ -n "$v" ] || v=soft25
W=/usr/share/backgrounds/maclaw
case "$v" in
  dark)     gtk=Arc-Dark; wm=Arc-Dark; icons=Papirus-Dark; wall=$W/maclaw-dark.jpg;     plank=MaClaw-Dark;  panel=0 ;;
  colorful) gtk=Arc;      wm=MaClaw-Frost; icons=Papirus;      wall=$W/maclaw-colorful.jpg; plank=MaClaw-Light; panel=0 ;;
  soft25) gtk=Arc; wm=MaClaw-Frost; icons=Papirus; wall=$W/maclaw-soft-25.jpg; plank=MaClaw-Light; panel=0 ;;
  soft40|soft55) gtk=Arc; wm=MaClaw-Frost; icons=Papirus; wall=$W/maclaw-soft-${v#soft}.jpg; plank=MaClaw-Light; panel=0 ;;
  soft-topbar) gtk=Arc; wm=MaClaw-Frost; icons=Papirus; wall=$W/maclaw-soft-40.jpg; plank=MaClaw-Light; panel=1 ;;
  topbar)   gtk=Arc;      wm=MaClaw-Frost; icons=Papirus;      wall=$W/maclaw-colorful.jpg; plank=MaClaw-Light; panel=1 ;;
  *)        v=clean; gtk=Arc; wm=MaClaw-Frost; icons=Papirus;      wall=$W/maclaw-soft-25.jpg;   plank=Transparent;  panel=0 ;;
esac
mkdir -p "$HOME/.config"; echo "$v" > "$HOME/.config/maclaw-theme"
q() { xfconf-query -c "$1" -p "$2" -n -t string -s "$3" 2>/dev/null || xfconf-query -c "$1" -p "$2" -s "$3"; }
q xsettings /Net/ThemeName "$gtk"
q xsettings /Net/IconThemeName "$icons"
q xfwm4 /general/theme "$wm"
# Setting the theme channel must not drop the dock reserve. Same value as
# DOCK_RESERVE_PX / maclaw-theme.sh.
xfconf-query -c xfwm4 -p /general/margin_bottom -n -t int -s 56 2>/dev/null
dconf write /net/launchpad/plank/docks/dock1/theme "'$plank'" 2>/dev/null
feh --no-fehbg --bg-fill "$wall" 2>/dev/null
if [ "$panel" = 1 ]; then
  pgrep -x xfce4-panel >/dev/null || (setsid xfce4-panel >/dev/null 2>&1 &)
else
  pgrep -x xfce4-panel >/dev/null && xfce4-panel --quit 2>/dev/null
fi
exit 0
