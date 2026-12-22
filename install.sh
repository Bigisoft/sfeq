#!/bin/sh
# Run as root on the phone (devel-su). Argument: private staging directory
# (default /tmp/sfeq) with sfeq.so, sfeq, sfeq.service, zz-sfeq.pa, sfeq.qml, ResponseCurve.qml, ChipRow.qml,
# sfeq.desktop and icon.png, owned by defaultuser or root and not writable by
# group or others. Files are copied into a root-only directory, checked, and
# installed from that copy. The sound service picks up the equalizer at its
# next start; restart it yourself (systemctl --user restart pulseaudio as the
# user) when no call is active.
set -e
S=${1:-/tmp/sfeq}
owner_ok() { o=$(stat -c %U "$1"); [ "$o" = defaultuser ] || [ "$o" = root ]; }
no_gw() { [ $(( 0$(stat -c %a "$1") & 022 )) -eq 0 ]; }
if [ -L "$S" ] || [ ! -d "$S" ] || ! owner_ok "$S" || ! no_gw "$S"; then
  echo "refusing $S: not a private directory"; exit 1
fi
P=$(mktemp -d /root/sfeq.XXXXXX)
trap 'rm -rf "$P"' EXIT
for f in sfeq.so sfeq sfeq.service zz-sfeq.pa sfeq-policy.conf sfeq.qml ResponseCurve.qml ChipRow.qml sfeq.desktop icon.png; do
  cp -P "$S/$f" "$P/$f"
  if [ -L "$P/$f" ] || [ ! -f "$P/$f" ]; then echo "refusing $S/$f"; exit 1; fi
done
install -d -m 755 /usr/local/lib64/ladspa /usr/share/sfeq/qml
install -m 755 "$P/sfeq.so" /usr/local/lib64/ladspa/sfeq.so
install -m 755 "$P/sfeq" /usr/local/bin/sfeq
install -m 644 "$P/sfeq.service" /usr/lib/systemd/user/sfeq.service
install -m 644 "$P/zz-sfeq.pa" /etc/pulse/default_sailfish.pa.d/zz-sfeq.pa
install -m 644 "$P/sfeq-policy.conf" /etc/pulse/xpolicy.conf.d/sfeq.conf
for f in sfeq.qml ResponseCurve.qml ChipRow.qml; do install -m 644 "$P/$f" /usr/share/sfeq/qml/$f; done
install -m 644 "$P/icon.png" /usr/share/sfeq/icon.png
install -m 644 "$P/sfeq.desktop" /usr/share/applications/sfeq.desktop
install -d -m 755 /usr/lib/systemd/user/post-user-session.target.wants
ln -sf ../sfeq.service /usr/lib/systemd/user/post-user-session.target.wants/sfeq.service
rm -rf "$S"
echo installed
# Uninstall: as the user: systemctl --user disable --now sfeq; then as root:
#   rm /etc/pulse/default_sailfish.pa.d/zz-sfeq.pa /etc/pulse/xpolicy.conf.d/sfeq.conf /usr/local/lib64/ladspa/sfeq.so \
#      /usr/local/bin/sfeq /usr/lib/systemd/user/sfeq.service \
#      /usr/lib/systemd/user/post-user-session.target.wants/sfeq.service \
#      /usr/share/applications/sfeq.desktop; rm -r /usr/share/sfeq
#   then restart the sound service as the user.